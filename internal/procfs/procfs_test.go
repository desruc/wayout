package procfs

import (
	"errors"
	"io/fs"
	"net/netip"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/desruc/wayout/internal/conntrack"
	"github.com/desruc/wayout/internal/netdev"
)

const testProcRoot = "testdata/proc"

func TestReadConntrack(t *testing.T) {
	tests := []struct {
		name string
		pid  int
		want conntrack.Table
	}{
		{
			name: "host",
			pid:  1,
			want: conntrack.Table{Entries: []conntrack.Entry{{
				Protocol: conntrack.ProtocolTCP,
				TCPState: conntrack.TCPStateEstablished,
				Original: conntrack.Tuple{Source: netip.MustParseAddrPort("172.17.0.2:40312"), Destination: netip.MustParseAddrPort("198.51.100.10:443")},
				Reply:    conntrack.Tuple{Source: netip.MustParseAddrPort("198.51.100.10:443"), Destination: netip.MustParseAddrPort("192.168.1.20:40312")},
				Assured:  true,
			}}},
		},
		{
			name: "container",
			pid:  4100,
			want: conntrack.Table{Entries: []conntrack.Entry{{
				Protocol: conntrack.ProtocolUDP,
				Original: conntrack.Tuple{Source: netip.MustParseAddrPort("10.8.0.2:51515"), Destination: netip.MustParseAddrPort("192.0.2.53:53")},
				Reply:    conntrack.Tuple{Source: netip.MustParseAddrPort("192.0.2.53:53"), Destination: netip.MustParseAddrPort("10.8.0.2:51515")},
			}}},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			table, err := ReadConntrack(testProcRoot, test.pid)
			if err != nil {
				t.Fatalf("ReadConntrack: %v", err)
			}
			if !reflect.DeepEqual(table, test.want) {
				t.Errorf("ReadConntrack =\n%+v\nwant\n%+v", table, test.want)
			}
		})
	}
}

func TestReadNetDev(t *testing.T) {
	tests := []struct {
		name string
		pid  int
		want []netdev.Interface
	}{
		{
			name: "host",
			pid:  1,
			want: []netdev.Interface{
				{Name: "lo", ReceivedBytes: 52000, ReceivedPackets: 400, TransmittedBytes: 52000, TransmittedPackets: 400},
				{Name: "eth0", ReceivedBytes: 9100000, ReceivedPackets: 12000, TransmittedBytes: 3400000, TransmittedPackets: 9000},
				{Name: "docker0", ReceivedBytes: 700000, ReceivedPackets: 5000, TransmittedBytes: 1200000, TransmittedPackets: 6000},
			},
		},
		{
			name: "container",
			pid:  4100,
			want: []netdev.Interface{
				{Name: "lo"},
				{Name: "eth0", ReceivedBytes: 800000, ReceivedPackets: 6000, TransmittedBytes: 650000, TransmittedPackets: 5000},
				{Name: "wg0", ReceivedBytes: 450000, ReceivedPackets: 3000, TransmittedBytes: 320000, TransmittedPackets: 2500},
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			interfaces, err := ReadNetDev(testProcRoot, test.pid)
			if err != nil {
				t.Fatalf("ReadNetDev: %v", err)
			}
			if !reflect.DeepEqual(interfaces, test.want) {
				t.Errorf("ReadNetDev =\n%+v\nwant\n%+v", interfaces, test.want)
			}
		})
	}
}

func TestReadReportsMissingFilesAsNotExist(t *testing.T) {
	tests := []struct {
		name     string
		read     func(procRoot string, pid int) error
		pid      int
		wantPath string
	}{
		{"conntrack of exited process", readConntrackError, 9999, "9999/net/nf_conntrack"},
		{"net dev of exited process", readNetDevError, 9999, "9999/net/dev"},
		{"conntrack missing for live process", readConntrackError, 4200, "4200/net/nf_conntrack"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := test.read(testProcRoot, test.pid)
			if !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("error = %v, want one that matches fs.ErrNotExist", err)
			}
			wantPath := filepath.Join(testProcRoot, test.wantPath)
			if err == nil || !strings.Contains(err.Error(), wantPath) {
				t.Errorf("error = %v, want it to name %s", err, wantPath)
			}
		})
	}
}

func TestReadNetDevNamesPathOfMalformedFile(t *testing.T) {
	_, err := ReadNetDev(testProcRoot, 4200)
	wantPrefix := filepath.Join(testProcRoot, "4200/net/dev") + ": line 3:"
	if err == nil || !strings.HasPrefix(err.Error(), wantPrefix) {
		t.Errorf("ReadNetDev error = %v, want it to start with %q", err, wantPrefix)
	}
}

func TestReadRejectsNonPositivePID(t *testing.T) {
	for _, read := range []func(procRoot string, pid int) error{readConntrackError, readNetDevError} {
		err := read(testProcRoot, 0)
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			t.Errorf("error = %v, want a PID error that does not match fs.ErrNotExist", err)
		}
	}
}

func readConntrackError(procRoot string, pid int) error {
	_, err := ReadConntrack(procRoot, pid)
	return err
}

func readNetDevError(procRoot string, pid int) error {
	_, err := ReadNetDev(procRoot, pid)
	return err
}
