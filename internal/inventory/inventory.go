package inventory

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/netip"
	"slices"
	"strings"

	"github.com/desruc/wayout/internal/docker"
	"github.com/desruc/wayout/internal/netdev"
	"github.com/desruc/wayout/internal/procfs"
)

type Inventory struct {
	Containers               []Container
	UnreadableContainerNames []string
}

type Container struct {
	ID               string
	Name             string
	NetworkMode      string
	Addresses        map[string]netip.Addr
	PID              int
	Namespace        Namespace
	Interfaces       []string
	ProxyEnvironment docker.ProxyEnvironment
}

type Namespace struct {
	Kind  NamespaceKind
	Owner string
}

type NamespaceKind string

const (
	OwnNamespace    NamespaceKind = "own"
	SharedNamespace NamespaceKind = "shared"
	HostNamespace   NamespaceKind = "host"
)

func Read(ctx context.Context, dockerClient *docker.Client, procRoot string, logger *slog.Logger) (Inventory, error) {
	runningContainers, err := inspectRunningContainers(ctx, dockerClient)
	if err != nil {
		return Inventory{}, err
	}

	var containers []Container
	var unreadableContainerNames []string
	for _, runningContainer := range runningContainers {
		container := Container{
			ID:               runningContainer.ID,
			Name:             runningContainer.Name,
			NetworkMode:      runningContainer.NetworkMode,
			Addresses:        addresses(runningContainer.Networks),
			PID:              runningContainer.PID,
			Namespace:        resolveNamespace(runningContainer, runningContainers),
			ProxyEnvironment: runningContainer.ProxyEnvironment,
		}
		if strings.HasPrefix(container.NetworkMode, containerNetworkModePrefix) && container.Namespace.Kind == OwnNamespace {
			logger.Warn("counted a container as its own namespace, because the container its network mode names isn't running", "container", container.Name, "network_mode", container.NetworkMode)
		}
		if container.Namespace.Kind != HostNamespace {
			container.Interfaces, err = readInterfaceNames(procRoot, container.PID)
			if errors.Is(err, fs.ErrNotExist) {
				logger.Warn("skipped a container that stopped while Wayout read it", "container", container.Name, "pid", container.PID, "error", err)
				unreadableContainerNames = append(unreadableContainerNames, container.Name)
				continue
			}
			if err != nil {
				return Inventory{}, fmt.Errorf("read the interfaces of container %s at PID %d: %w", container.Name, container.PID, err)
			}
		}
		containers = append(containers, container)
	}

	containers, err = keepContainersWithUnchangedPIDs(ctx, dockerClient, containers, logger)
	if err != nil {
		return Inventory{}, err
	}
	if err := requireDistinctPIDs(containers); err != nil {
		return Inventory{}, err
	}
	return Inventory{Containers: separateUnconfirmedSharers(containers, logger), UnreadableContainerNames: unreadableContainerNames}, nil
}

func (container Container) IsVPN() bool {
	return slices.ContainsFunc(container.Interfaces, func(interfaceName string) bool {
		return netdev.Interface{Name: interfaceName}.IsTunnel()
	})
}

const (
	hostNetworkMode            = "host"
	containerNetworkModePrefix = "container:"
)

func inspectRunningContainers(ctx context.Context, dockerClient *docker.Client) ([]docker.Container, error) {
	containerIDs, err := dockerClient.ListContainerIDs(ctx)
	if err != nil {
		return nil, err
	}

	var runningContainers []docker.Container
	for _, containerID := range containerIDs {
		container, err := dockerClient.InspectContainer(ctx, containerID)
		if err != nil {
			return nil, err
		}
		if container.PID > 0 {
			runningContainers = append(runningContainers, container)
		}
	}
	return runningContainers, nil
}

func resolveNamespace(container docker.Container, runningContainers []docker.Container) Namespace {
	ownNamespace := Namespace{Kind: OwnNamespace, Owner: container.Name}
	joinedContainer := container
	for range runningContainers {
		if joinedContainer.NetworkMode == hostNetworkMode {
			return Namespace{Kind: HostNamespace}
		}
		joinedReference, joinsContainer := strings.CutPrefix(joinedContainer.NetworkMode, containerNetworkModePrefix)
		if !joinsContainer {
			if joinedContainer.ID == container.ID {
				return ownNamespace
			}
			return Namespace{Kind: SharedNamespace, Owner: joinedContainer.Name}
		}
		joinedIndex := slices.IndexFunc(runningContainers, func(candidate docker.Container) bool {
			return candidate.ID == joinedReference || candidate.Name == joinedReference
		})
		if joinedIndex == -1 {
			return ownNamespace
		}
		joinedContainer = runningContainers[joinedIndex]
	}
	return ownNamespace
}

func keepContainersWithUnchangedPIDs(ctx context.Context, dockerClient *docker.Client, containers []Container, logger *slog.Logger) ([]Container, error) {
	var unchangedContainers []Container
	for _, container := range containers {
		reinspectedContainer, err := dockerClient.InspectContainer(ctx, container.ID)
		if err != nil {
			return nil, err
		}
		if reinspectedContainer.PID != container.PID {
			logger.Warn("skipped a container whose init process changed while Wayout read it", "container", container.Name, "pid", container.PID, "current_pid", reinspectedContainer.PID)
			continue
		}
		unchangedContainers = append(unchangedContainers, container)
	}
	return unchangedContainers, nil
}

func requireDistinctPIDs(containers []Container) error {
	containerNamesByPID := map[int]string{}
	for _, container := range containers {
		if otherContainerName, taken := containerNamesByPID[container.PID]; taken {
			return fmt.Errorf("containers %s and %s both report init PID %d, so Wayout can't tell whose network namespace it is", otherContainerName, container.Name, container.PID)
		}
		containerNamesByPID[container.PID] = container.Name
	}
	return nil
}

func separateUnconfirmedSharers(containers []Container, logger *slog.Logger) []Container {
	for index, container := range containers {
		if container.Namespace.Kind != SharedNamespace {
			continue
		}
		ownerIndex := slices.IndexFunc(containers, func(candidate Container) bool { return candidate.Name == container.Namespace.Owner })
		if ownerIndex == -1 || !slices.Equal(containers[ownerIndex].Interfaces, container.Interfaces) {
			logger.Warn("counted a container as its own namespace, because Wayout couldn't confirm it is in the namespace its network mode names", "container", container.Name, "network_mode", container.NetworkMode)
			containers[index].Namespace = Namespace{Kind: OwnNamespace, Owner: container.Name}
		}
	}
	return containers
}

func addresses(networks map[string]docker.NetworkEndpoint) map[string]netip.Addr {
	networkAddresses := map[string]netip.Addr{}
	for networkName, endpoint := range networks {
		if endpoint.IPv4Address.IsValid() {
			networkAddresses[networkName] = endpoint.IPv4Address
		}
	}
	return networkAddresses
}

func readInterfaceNames(procRoot string, pid int) ([]string, error) {
	interfaces, err := procfs.ReadNetDev(procRoot, pid)
	if err != nil {
		return nil, err
	}
	interfaceNames := make([]string, 0, len(interfaces))
	for _, networkInterface := range interfaces {
		interfaceNames = append(interfaceNames, networkInterface.Name)
	}
	return interfaceNames, nil
}
