package store

import (
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/desruc/wayout/internal/conntrack"
)

func TestWriteMinuteAddsToAMinuteWrittenBefore(t *testing.T) {
	store := openStore(t, t.TempDir())
	minuteStart := time.Date(2026, 12, 19, 10, 4, 0, 0, time.UTC)
	insertContainers(t, store, "app-1")

	for _, minute := range []Minute{
		{
			Start: minuteStart,
			Traffic: []Traffic{
				{ContainerName: "app-1", ReceivedBytes: 1000, TransmittedBytes: 100},
				{ContainerName: "vpn-1", ReceivedBytes: 5000, TransmittedBytes: 500, Tunnel: &TunnelTraffic{ReceivedBytes: 4000, TransmittedBytes: 400}},
			},
			Destinations: []Destination{
				{ContainerName: "app-1", Protocol: conntrack.ProtocolTCP, Address: netip.MustParseAddrPort("198.51.100.7:443"), ConnectionCount: 2},
				{ContainerName: "vpn-1", Protocol: conntrack.ProtocolICMP, Address: netip.MustParseAddrPort("192.0.2.1:0"), ConnectionCount: 1},
			},
		},
		{
			Start: minuteStart,
			Traffic: []Traffic{
				{ContainerName: "app-1", ReceivedBytes: 10, TransmittedBytes: 1, Tunnel: &TunnelTraffic{ReceivedBytes: 7, TransmittedBytes: 3}},
				{ContainerName: "vpn-1", ReceivedBytes: 50, TransmittedBytes: 5},
			},
			Destinations: []Destination{
				{ContainerName: "app-1", Protocol: conntrack.ProtocolTCP, Address: netip.MustParseAddrPort("198.51.100.7:443"), ConnectionCount: 1},
				{ContainerName: "app-1", Protocol: conntrack.ProtocolUDP, Address: netip.MustParseAddrPort("198.51.100.7:443"), ConnectionCount: 1},
			},
		},
	} {
		if err := store.WriteMinute(t.Context(), minute); err != nil {
			t.Fatalf("WriteMinute: %v", err)
		}
	}

	for _, check := range []struct {
		query string
		want  []string
	}{
		{"SELECT name FROM containers ORDER BY id", []string{"app-1", "vpn-1"}},
		{
			"SELECT concat_ws(' ', name, minute, received_bytes, transmitted_bytes, ifnull(tunnel_received_bytes, 'null'), ifnull(tunnel_transmitted_bytes, 'null')) FROM traffic_minute JOIN containers ON id = container_id ORDER BY name",
			[]string{"app-1 1797674640 1010 101 7 3", "vpn-1 1797674640 5050 505 4000 400"},
		},
		{
			"SELECT concat_ws(' ', name, minute, protocol, destination_address, destination_port, connection_count, ifnull(bytes, 'null')) FROM connections_minute JOIN containers ON id = container_id ORDER BY name, protocol",
			[]string{"app-1 1797674640 tcp 198.51.100.7 443 3 null", "app-1 1797674640 udp 198.51.100.7 443 1 null", "vpn-1 1797674640 icmp 192.0.2.1 0 1 null"},
		},
	} {
		if got := queryStrings(t, store, check.query); !slices.Equal(got, check.want) {
			t.Errorf("%s = %v, want %v", check.query, got, check.want)
		}
	}
}

func TestWriteMinuteWritesNothingWhenARowIsRejected(t *testing.T) {
	store := openStore(t, t.TempDir())

	err := store.WriteMinute(t.Context(), Minute{
		Start:   time.Date(2026, 12, 19, 10, 4, 0, 0, time.UTC),
		Traffic: []Traffic{{ContainerName: "app-1", ReceivedBytes: 1000, TransmittedBytes: 100}},
		Destinations: []Destination{
			{ContainerName: "app-1", Protocol: conntrack.ProtocolTCP, Address: netip.MustParseAddrPort("198.51.100.7:0"), ConnectionCount: 1},
		},
	})

	if err == nil {
		t.Fatal("WriteMinute with a TCP destination on port 0 succeeded, want the schema to reject it")
	}
	for _, table := range []string{"containers", "traffic_minute", "connections_minute"} {
		if rowCount := queryStrings(t, store, "SELECT count(*) FROM "+table); !slices.Equal(rowCount, []string{"0"}) {
			t.Errorf("%s has %v rows, want 0", table, rowCount)
		}
	}
}
