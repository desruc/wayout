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

func ReadConntrack(procRoot string, pid int) (conntrack.Table, error) {
	conntrackPath, err := netFilePath(procRoot, pid, "nf_conntrack")
	if err != nil {
		return conntrack.Table{}, err
	}
	contents, err := os.ReadFile(conntrackPath)
	if err != nil {
		return conntrack.Table{}, err
	}
	return conntrack.Parse(contents), nil
}

func ReadNetDev(procRoot string, pid int) ([]netdev.Interface, error) {
	netDevPath, err := netFilePath(procRoot, pid, "dev")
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

func netFilePath(procRoot string, pid int, fileName string) (string, error) {
	if pid < 1 {
		return "", fmt.Errorf("want a PID of 1 or more, got %d", pid)
	}
	return filepath.Join(procRoot, strconv.Itoa(pid), "net", fileName), nil
}
