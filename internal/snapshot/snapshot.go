package snapshot

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"

	"github.com/desruc/wayout/internal/docker"
	"github.com/desruc/wayout/internal/procfs"
)

const (
	procFolder        = "proc"
	dockerFolder      = "docker"
	containerListFile = "containers.json"
	containersFolder  = "containers"
	networksFile      = "networks.json"
)

const hostPID = 1

func Capture(ctx context.Context, dockerClient *docker.Client, procRoot, folder string, logger *slog.Logger) error {
	if err := requireEmptyFolder(folder); err != nil {
		return err
	}

	raw, err := capture(ctx, dockerClient, procRoot, logger)
	if err != nil {
		return err
	}
	return sanitiseAndWrite(raw, folder, logger)
}

func SanitiseFolder(rawFolder, folder string, logger *slog.Logger) error {
	if err := requireEmptyFolder(folder); err != nil {
		return err
	}

	raw, err := load(rawFolder)
	if err != nil {
		return fmt.Errorf("read the raw snapshot in %s: %w", rawFolder, err)
	}
	return sanitiseAndWrite(raw, folder, logger)
}

func CaptureRaw(ctx context.Context, dockerClient *docker.Client, procRoot, folder string, logger *slog.Logger) error {
	if err := requireEmptyFolder(folder); err != nil {
		return err
	}

	raw, err := capture(ctx, dockerClient, procRoot, logger)
	if err != nil {
		return err
	}
	if err := writeRaw(raw, folder); err != nil {
		return err
	}

	logger.Info("wrote raw snapshot", "folder", folder, "containers", len(raw.containers), "pids", len(raw.netFiles))
	logger.Warn("the snapshot is raw: it holds this server's real IP addresses, container names and every public destination, so don't share or commit it")
	return nil
}

type contents struct {
	containers []docker.Container
	networks   []docker.Network
	netFiles   map[int]map[procfs.NetFile][]byte
}

func capture(ctx context.Context, dockerClient *docker.Client, procRoot string, logger *slog.Logger) (contents, error) {
	captured := contents{netFiles: map[int]map[procfs.NetFile][]byte{}}
	if err := captured.addNetFiles(procRoot, hostPID); err != nil {
		return contents{}, fmt.Errorf("read the host's network files at PID %d: %w", hostPID, err)
	}

	containerIDs, err := dockerClient.ListContainerIDs(ctx)
	if err != nil {
		return contents{}, err
	}
	for _, containerID := range containerIDs {
		container, err := dockerClient.InspectContainer(ctx, containerID)
		if err != nil {
			return contents{}, err
		}
		captured.containers = append(captured.containers, container)

		if container.PID == 0 {
			continue
		}
		err = captured.addNetFiles(procRoot, container.PID)
		if errors.Is(err, fs.ErrNotExist) {
			logger.Warn("skipped the network files of a container that stopped during the snapshot", "container", container.Name, "pid", container.PID, "error", err)
			continue
		}
		if err != nil {
			return contents{}, fmt.Errorf("read the network files of container %s at PID %d: %w", container.Name, container.PID, err)
		}
	}

	captured.networks, err = dockerClient.ListNetworks(ctx)
	if err != nil {
		return contents{}, err
	}
	return captured, nil
}

func load(rawFolder string) (contents, error) {
	loaded := contents{netFiles: map[int]map[procfs.NetFile][]byte{}}

	containerList, err := os.ReadFile(filepath.Join(rawFolder, dockerFolder, containerListFile))
	if err != nil {
		return contents{}, err
	}
	containerIDs, err := docker.UnmarshalContainerList(containerList)
	if err != nil {
		return contents{}, fmt.Errorf("%s: %w", containerListFile, err)
	}
	for _, containerID := range containerIDs {
		encodedContainer, err := os.ReadFile(filepath.Join(rawFolder, containerPath(containerID)))
		if err != nil {
			return contents{}, err
		}
		container, err := docker.UnmarshalContainer(encodedContainer)
		if err != nil {
			return contents{}, fmt.Errorf("%s: %w", containerPath(containerID), err)
		}
		loaded.containers = append(loaded.containers, container)
	}

	encodedNetworks, err := os.ReadFile(filepath.Join(rawFolder, dockerFolder, networksFile))
	if err != nil {
		return contents{}, err
	}
	loaded.networks, err = docker.UnmarshalNetworks(encodedNetworks)
	if err != nil {
		return contents{}, fmt.Errorf("%s: %w", networksFile, err)
	}

	procRoot := filepath.Join(rawFolder, procFolder)
	pidEntries, err := os.ReadDir(procRoot)
	if err != nil {
		return contents{}, err
	}
	for _, pidEntry := range pidEntries {
		pid, err := strconv.Atoi(pidEntry.Name())
		if err != nil {
			return contents{}, fmt.Errorf("%s: want only PID folders, found %s", procRoot, pidEntry.Name())
		}
		if err := loaded.addNetFiles(procRoot, pid); err != nil {
			return contents{}, err
		}
	}
	return loaded, nil
}

func (snapshotContents contents) addNetFiles(procRoot string, pid int) error {
	netFiles := map[procfs.NetFile][]byte{}
	for _, netFile := range procfs.NetFiles() {
		fileContents, err := procfs.ReadNetFile(procRoot, pid, netFile)
		if err != nil {
			return err
		}
		netFiles[netFile] = fileContents
	}
	snapshotContents.netFiles[pid] = netFiles
	return nil
}

func (snapshotContents contents) files() (map[string][]byte, error) {
	files := map[string][]byte{}

	containerIDs := make([]string, 0, len(snapshotContents.containers))
	for _, container := range snapshotContents.containers {
		containerIDs = append(containerIDs, container.ID)
		encodedContainer, err := docker.MarshalContainer(container)
		if err != nil {
			return nil, err
		}
		files[containerPath(container.ID)] = encodedContainer
	}
	containerList, err := docker.MarshalContainerList(containerIDs)
	if err != nil {
		return nil, err
	}
	files[filepath.Join(dockerFolder, containerListFile)] = containerList

	encodedNetworks, err := docker.MarshalNetworks(snapshotContents.networks)
	if err != nil {
		return nil, err
	}
	files[filepath.Join(dockerFolder, networksFile)] = encodedNetworks

	for pid, netFiles := range snapshotContents.netFiles {
		for netFile, fileContents := range netFiles {
			snapshotPath, err := procfs.NetFilePath(procFolder, pid, netFile)
			if err != nil {
				return nil, err
			}
			files[snapshotPath] = fileContents
		}
	}
	return files, nil
}

func containerPath(containerID string) string {
	return filepath.Join(dockerFolder, containersFolder, containerID+".json")
}

type permissions struct {
	folder fs.FileMode
	file   fs.FileMode
}

var (
	rawPermissions       = permissions{folder: 0o700, file: 0o600}
	sanitisedPermissions = permissions{folder: 0o755, file: 0o644}
)

func sanitiseAndWrite(raw contents, folder string, logger *slog.Logger) error {
	sanitised, err := sanitise(raw)
	if err != nil {
		return fmt.Errorf("sanitise the snapshot: %w", err)
	}
	if err := sanitised.write(folder); err != nil {
		return err
	}

	logger.Info("wrote sanitised snapshot", "folder", folder, "containers", len(sanitised.contents.containers), "pids", len(sanitised.contents.netFiles))
	logger.Info("public IP addresses, ports from 1024 up, and container, network, interface and proxy host names are replaced; private IP addresses, ports below 1024, PIDs and traffic counters are kept as they are, so check the snapshot before you share it")
	return nil
}

func (sanitised sanitisedContents) write(folder string) error {
	files, err := sanitised.contents.files()
	if err != nil {
		return err
	}
	return writeFiles(files, folder, sanitisedPermissions)
}

func writeRaw(raw contents, folder string) error {
	files, err := raw.files()
	if err != nil {
		return err
	}
	return writeFiles(files, folder, rawPermissions)
}

func writeFiles(files map[string][]byte, folder string, filePermissions permissions) error {
	for snapshotPath, fileContents := range files {
		fullPath := filepath.Join(folder, snapshotPath)
		if err := os.MkdirAll(filepath.Dir(fullPath), filePermissions.folder); err != nil {
			return removeWritten(folder, err)
		}
		if err := os.WriteFile(fullPath, fileContents, filePermissions.file); err != nil {
			return removeWritten(folder, err)
		}
	}
	return nil
}

func removeWritten(folder string, writeErr error) error {
	removeErr := errors.Join(
		os.RemoveAll(filepath.Join(folder, procFolder)),
		os.RemoveAll(filepath.Join(folder, dockerFolder)),
	)
	if removeErr != nil {
		return fmt.Errorf("write snapshot: %w; removing the partial snapshot from %s also failed: %w", writeErr, folder, removeErr)
	}
	return fmt.Errorf("write snapshot: %w", writeErr)
}

func requireEmptyFolder(folder string) error {
	entries, err := os.ReadDir(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("%s is not empty: give a new or empty folder, so the snapshot isn't mixed with other files", folder)
	}
	return nil
}
