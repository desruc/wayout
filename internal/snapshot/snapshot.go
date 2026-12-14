package snapshot

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/desruc/wayout/internal/docker"
	"github.com/desruc/wayout/internal/procfs"
)

const (
	procFolder   = "proc"
	dockerFolder = "docker"
)

const hostPID = 1

func CaptureRaw(ctx context.Context, dockerClient *docker.Client, procRoot, folder string, logger *slog.Logger) error {
	if err := requireEmptyFolder(folder); err != nil {
		return err
	}

	capture := rawCapture{files: map[string][]byte{}}
	if err := capture.read(ctx, dockerClient, procRoot, logger); err != nil {
		return err
	}
	if err := capture.write(folder); err != nil {
		return err
	}

	logger.Info("wrote raw snapshot", "folder", folder, "containers", capture.containerCount, "pids", capture.pidCount)
	logger.Warn("the snapshot is raw: it holds this server's real IP addresses, container names and every public destination, so don't share or commit it")
	return nil
}

type rawCapture struct {
	files          map[string][]byte
	containerCount int
	pidCount       int
}

func (capture *rawCapture) read(ctx context.Context, dockerClient *docker.Client, procRoot string, logger *slog.Logger) error {
	if err := capture.addNetFiles(procRoot, hostPID); err != nil {
		return fmt.Errorf("read the host's network files at PID %d: %w", hostPID, err)
	}

	containerIDs, err := dockerClient.ListContainerIDs(ctx)
	if err != nil {
		return err
	}
	containerList, err := docker.MarshalContainerList(containerIDs)
	if err != nil {
		return err
	}
	capture.addDockerFile("containers.json", containerList)

	for _, containerID := range containerIDs {
		container, err := dockerClient.InspectContainer(ctx, containerID)
		if err != nil {
			return err
		}
		encodedContainer, err := docker.MarshalContainer(container)
		if err != nil {
			return err
		}
		capture.addDockerFile(filepath.Join("containers", containerID+".json"), encodedContainer)
		capture.containerCount++

		if container.PID == 0 {
			continue
		}
		err = capture.addNetFiles(procRoot, container.PID)
		if errors.Is(err, fs.ErrNotExist) {
			logger.Warn("skipped the network files of a container that stopped during the snapshot", "container", container.Name, "pid", container.PID, "error", err)
			continue
		}
		if err != nil {
			return fmt.Errorf("read the network files of container %s at PID %d: %w", container.Name, container.PID, err)
		}
	}

	networks, err := dockerClient.ListNetworks(ctx)
	if err != nil {
		return err
	}
	encodedNetworks, err := docker.MarshalNetworks(networks)
	if err != nil {
		return err
	}
	capture.addDockerFile("networks.json", encodedNetworks)
	return nil
}

func (capture *rawCapture) addNetFiles(procRoot string, pid int) error {
	netFiles := map[string][]byte{}
	for _, netFile := range procfs.NetFiles() {
		contents, err := procfs.ReadNetFile(procRoot, pid, netFile)
		if err != nil {
			return err
		}
		snapshotPath, err := procfs.NetFilePath(procFolder, pid, netFile)
		if err != nil {
			return err
		}
		netFiles[snapshotPath] = contents
	}

	for snapshotPath, contents := range netFiles {
		capture.files[snapshotPath] = contents
	}
	capture.pidCount++
	return nil
}

func (capture *rawCapture) addDockerFile(name string, contents []byte) {
	capture.files[filepath.Join(dockerFolder, name)] = contents
}

func (capture *rawCapture) write(folder string) error {
	for snapshotPath, contents := range capture.files {
		fullPath := filepath.Join(folder, snapshotPath)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o700); err != nil {
			return removeWritten(folder, err)
		}
		if err := os.WriteFile(fullPath, contents, 0o600); err != nil {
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
