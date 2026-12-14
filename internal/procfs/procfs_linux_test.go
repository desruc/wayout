package procfs

import (
	"os"
	"slices"
	"testing"

	"github.com/desruc/wayout/internal/netdev"
)

func TestReadNetDevOfRunningProcess(t *testing.T) {
	interfaces, err := ReadNetDev("/proc", os.Getpid())
	if err != nil {
		t.Fatalf("ReadNetDev: %v", err)
	}
	hasLoopback := slices.ContainsFunc(interfaces, func(networkInterface netdev.Interface) bool {
		return networkInterface.Name == "lo"
	})
	if !hasLoopback {
		t.Errorf("ReadNetDev = %+v, want it to include lo", interfaces)
	}
}
