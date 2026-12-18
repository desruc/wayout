package inventory

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/netip"
	"slices"

	"github.com/desruc/wayout/internal/docker"
	"github.com/desruc/wayout/internal/netdev"
	"github.com/desruc/wayout/internal/procfs"
)

type Inventory struct {
	Containers []Container
}

type Container struct {
	ID          string
	Name        string
	NetworkMode string
	Addresses   map[string]netip.Addr
	PID         int
	Namespace   Namespace
	Interfaces  []string
}

type Namespace struct {
	Kind  NamespaceKind
	Owner string
}

type NamespaceKind string

const (
	OwnNamespace  NamespaceKind = "own"
	HostNamespace NamespaceKind = "host"
)

func Read(ctx context.Context, dockerClient *docker.Client, procRoot string, logger *slog.Logger) (Inventory, error) {
	runningContainers, err := inspectRunningContainers(ctx, dockerClient)
	if err != nil {
		return Inventory{}, err
	}

	var containers []Container
	for _, runningContainer := range runningContainers {
		container := Container{
			ID:          runningContainer.ID,
			Name:        runningContainer.Name,
			NetworkMode: runningContainer.NetworkMode,
			Addresses:   addresses(runningContainer.Networks),
			PID:         runningContainer.PID,
			Namespace:   resolveNamespace(runningContainer),
		}
		if container.Namespace.Kind != HostNamespace {
			container.Interfaces, err = readInterfaceNames(procRoot, container.PID)
			if errors.Is(err, fs.ErrNotExist) {
				logger.Warn("skipped a container that stopped while Wayout read it", "container", container.Name, "pid", container.PID, "error", err)
				continue
			}
			if err != nil {
				return Inventory{}, fmt.Errorf("read the interfaces of container %s at PID %d: %w", container.Name, container.PID, err)
			}
		}
		containers = append(containers, container)
	}
	return Inventory{Containers: containers}, nil
}

func (container Container) IsVPN() bool {
	return slices.ContainsFunc(container.Interfaces, func(interfaceName string) bool {
		return netdev.Interface{Name: interfaceName}.IsTunnel()
	})
}

const hostNetworkMode = "host"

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

func resolveNamespace(container docker.Container) Namespace {
	if container.NetworkMode == hostNetworkMode {
		return Namespace{Kind: HostNamespace}
	}
	return Namespace{Kind: OwnNamespace, Owner: container.Name}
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
