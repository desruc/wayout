package procfs

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/desruc/wayout/internal/conntrack"
	"github.com/desruc/wayout/internal/netdev"
)

type NetFile string

const (
	ConntrackFile NetFile = "nf_conntrack"
	NetDevFile    NetFile = "dev"
)

func NetFiles() []NetFile {
	return []NetFile{ConntrackFile, NetDevFile}
}

func ReadConntrack(procRoot string, pid int) (conntrack.Table, error) {
	contents, err := ReadNetFile(procRoot, pid, ConntrackFile)
	if err != nil {
		return conntrack.Table{}, err
	}
	return conntrack.Parse(contents), nil
}

func ReadNetDev(procRoot string, pid int) ([]netdev.Interface, error) {
	netDevPath, err := NetFilePath(procRoot, pid, NetDevFile)
	if err != nil {
		return nil, err
	}
	contents, err := os.ReadFile(netDevPath)
	if err != nil {
		return nil, err
	}
	interfaces, err := netdev.Parse(bytes.NewReader(contents))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", netDevPath, err)
	}
	return interfaces, nil
}

func ReadNetFile(procRoot string, pid int, file NetFile) ([]byte, error) {
	netFilePath, err := NetFilePath(procRoot, pid, file)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(netFilePath)
}

func NetFilePath(procRoot string, pid int, file NetFile) (string, error) {
	if pid < 1 {
		return "", fmt.Errorf("want a PID of 1 or more, got %d", pid)
	}
	return filepath.Join(procRoot, strconv.Itoa(pid), "net", string(file)), nil
}
