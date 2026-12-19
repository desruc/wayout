package aggregate

import (
	"fmt"
	"net/netip"
	"reflect"
	"testing"
	"time"

	"github.com/desruc/wayout/internal/attribution"
	"github.com/desruc/wayout/internal/conntrack"
	"github.com/desruc/wayout/internal/inventory"
	"github.com/desruc/wayout/internal/netdev"
	"github.com/desruc/wayout/internal/store"
)

var firstMinute = time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)

func TestTrafficCountsCounterDeltasAndTreatsADecreaseAsAReset(t *testing.T) {
	aggregator := New()
	for _, sample := range []struct {
		secondsAfterFirstMinute int
		interfaces              map[string][]netdev.Interface
	}{
		{5, map[string][]netdev.Interface{
			"app-1": {counters("lo", 0, 0), counters("eth0", 10_000, 1_000)},
			"app-2": {counters("eth0", 900_000, 90_000)},
			"vpn-1": {counters("eth0", 50_000, 5_000), counters("tun0", 40_000, 4_000)},
		}},
		{15, map[string][]netdev.Interface{
			"app-1": {counters("lo", 7_000, 7_000), counters("eth0", 10_500, 1_100)},
			"app-2": {counters("eth0", 900_300, 90_030)},
			"app-3": {counters("eth0", 8_000_000, 800_000)},
			"vpn-1": {counters("eth0", 51_000, 5_200), counters("tun0", 40_800, 4_100)},
		}},
		{25, map[string][]netdev.Interface{
			"app-1": {counters("lo", 9_000, 9_000), counters("eth0", 10_600, 1_150)},
			"app-2": {counters("eth0", 200, 20)},
			"app-3": {counters("eth0", 8_000_100, 800_010)},
			"vpn-1": {counters("eth0", 52_000, 5_400), counters("tun0", 300, 30)},
		}},
		{65, map[string][]netdev.Interface{
			"app-1": {counters("lo", 9_500, 9_500), counters("eth0", 10_600, 1_150)},
			"vpn-1": {counters("eth0", 52_500, 5_500), counters("tun0", 700, 70)},
		}},
	} {
		interfacesByNamespace := map[inventory.Namespace][]netdev.Interface{}
		for containerName, interfaces := range sample.interfaces {
			interfacesByNamespace[inventory.Namespace{Kind: inventory.OwnNamespace, Owner: containerName}] = interfaces
		}
		aggregator.Add(Sample{Time: firstMinute.Add(time.Duration(sample.secondsAfterFirstMinute) * time.Second), InterfacesByNamespace: interfacesByNamespace})
	}

	wantFirstMinute := []store.Minute{{
		Start: firstMinute,
		Traffic: []store.Traffic{
			{ContainerName: "app-1", ReceivedBytes: 600, TransmittedBytes: 150},
			{ContainerName: "app-2", ReceivedBytes: 500, TransmittedBytes: 50},
			{ContainerName: "app-3", ReceivedBytes: 100, TransmittedBytes: 10},
			{ContainerName: "vpn-1", ReceivedBytes: 2_000, TransmittedBytes: 400, Tunnel: &store.TunnelTraffic{ReceivedBytes: 1_100, TransmittedBytes: 130}},
		},
	}}
	if got := aggregator.TakeCompletedMinutes(firstMinute.Add(65 * time.Second)); !reflect.DeepEqual(got, wantFirstMinute) {
		t.Errorf("TakeCompletedMinutes during the second minute = %s, want %s", formatMinutes(got), formatMinutes(wantFirstMinute))
	}

	wantSecondMinute := []store.Minute{{
		Start: firstMinute.Add(time.Minute),
		Traffic: []store.Traffic{
			{ContainerName: "app-1", ReceivedBytes: 0, TransmittedBytes: 0},
			{ContainerName: "vpn-1", ReceivedBytes: 500, TransmittedBytes: 100, Tunnel: &store.TunnelTraffic{ReceivedBytes: 400, TransmittedBytes: 40}},
		},
	}}
	if got := aggregator.TakeCompletedMinutes(firstMinute.Add(2 * time.Minute)); !reflect.DeepEqual(got, wantSecondMinute) {
		t.Errorf("TakeCompletedMinutes during the third minute = %s, want %s", formatMinutes(got), formatMinutes(wantSecondMinute))
	}
	if got := aggregator.TakeCompletedMinutes(firstMinute.Add(2 * time.Minute)); got != nil {
		t.Errorf("TakeCompletedMinutes again = %s, want nothing", formatMinutes(got))
	}
}

func TestTrafficIsStoredOnlyForContainersWithTheirOwnNamespace(t *testing.T) {
	aggregator := New()
	ownNamespace := inventory.Namespace{Kind: inventory.OwnNamespace, Owner: "app-1"}
	sharedNamespace := inventory.Namespace{Kind: inventory.SharedNamespace, Owner: "app-1"}
	hostNamespace := inventory.Namespace{Kind: inventory.HostNamespace}
	for sampleIndex, receivedBytes := range []uint64{1_000, 1_500} {
		aggregator.Add(Sample{
			Time: firstMinute.Add(time.Duration(sampleIndex*10) * time.Second),
			InterfacesByNamespace: map[inventory.Namespace][]netdev.Interface{
				ownNamespace:    {counters("eth0", receivedBytes, 100)},
				sharedNamespace: {counters("eth0", receivedBytes*3, 100)},
				hostNamespace:   {counters("br0", receivedBytes*5, 100)},
			},
		})
	}

	want := []store.Minute{{Start: firstMinute, Traffic: []store.Traffic{{ContainerName: "app-1", ReceivedBytes: 500}}}}
	if got := aggregator.TakeCompletedMinutes(firstMinute.Add(time.Minute)); !reflect.DeepEqual(got, want) {
		t.Errorf("TakeCompletedMinutes = %s, want only app-1's own namespace %s", formatMinutes(got), formatMinutes(want))
	}
}

func TestConnectionsCountEachConnectionOncePerMinute(t *testing.T) {
	aggregator := New()
	longConnection := outgoing("app-1", "172.18.0.5:40000", "198.51.100.7:443")
	secondConnection := outgoing("app-1", "172.18.0.5:40001", "198.51.100.7:443")
	proxyConnection := conntrack.Tuple{Source: netip.MustParseAddrPort("172.18.0.6:41000"), Destination: netip.MustParseAddrPort("172.18.0.3:8888")}
	vpnNamespace := inventory.Namespace{Kind: inventory.OwnNamespace, Owner: "vpn-1"}
	clientNamespace := inventory.Namespace{Kind: inventory.OwnNamespace, Owner: "app-2"}
	hostNamespace := inventory.Namespace{Kind: inventory.HostNamespace}

	for second := 0; second < 60; second += 10 {
		connections := []attribution.Connection{
			longConnection,
			{Namespace: vpnNamespace, Direction: attribution.IncomingFromContainer, Client: clientNamespace, Protocol: conntrack.ProtocolTCP, Original: proxyConnection},
			{Namespace: clientNamespace, Direction: attribution.Outgoing, Protocol: conntrack.ProtocolTCP, Original: proxyConnection},
		}
		if second == 30 {
			connections = append(connections, secondConnection, attribution.Connection{
				Namespace: hostNamespace,
				Direction: attribution.Outgoing,
				Protocol:  conntrack.ProtocolUDP,
				Original:  conntrack.Tuple{Source: netip.MustParseAddrPort("192.168.1.53:50000"), Destination: netip.MustParseAddrPort("203.0.113.9:53")},
			})
		}
		aggregator.Add(Sample{Time: firstMinute.Add(time.Duration(second) * time.Second), Connections: connections})
	}
	aggregator.Add(Sample{Time: firstMinute.Add(70 * time.Second), Connections: []attribution.Connection{longConnection}})

	want := []store.Minute{
		{
			Start: firstMinute,
			Destinations: []store.Destination{
				{ContainerName: HostContainerName, Protocol: conntrack.ProtocolUDP, Address: netip.MustParseAddrPort("203.0.113.9:53"), ConnectionCount: 1},
				{ContainerName: "app-1", Protocol: conntrack.ProtocolTCP, Address: netip.MustParseAddrPort("198.51.100.7:443"), ConnectionCount: 2},
				{ContainerName: "app-2", Protocol: conntrack.ProtocolTCP, Address: netip.MustParseAddrPort("172.18.0.3:8888"), ConnectionCount: 1},
			},
		},
		{
			Start: firstMinute.Add(time.Minute),
			Destinations: []store.Destination{
				{ContainerName: "app-1", Protocol: conntrack.ProtocolTCP, Address: netip.MustParseAddrPort("198.51.100.7:443"), ConnectionCount: 1},
			},
		},
	}
	if got := aggregator.TakeCompletedMinutes(firstMinute.Add(2 * time.Minute)); !reflect.DeepEqual(got, want) {
		t.Errorf("TakeCompletedMinutes = %s, want %s", formatMinutes(got), formatMinutes(want))
	}
}

func counters(interfaceName string, receivedBytes, transmittedBytes uint64) netdev.Interface {
	return netdev.Interface{Name: interfaceName, ReceivedBytes: receivedBytes, TransmittedBytes: transmittedBytes}
}

func outgoing(containerName, source, destination string) attribution.Connection {
	return attribution.Connection{
		Namespace: inventory.Namespace{Kind: inventory.OwnNamespace, Owner: containerName},
		Direction: attribution.Outgoing,
		Protocol:  conntrack.ProtocolTCP,
		Original:  conntrack.Tuple{Source: netip.MustParseAddrPort(source), Destination: netip.MustParseAddrPort(destination)},
	}
}

func formatMinutes(minutes []store.Minute) string {
	var text string
	for _, minute := range minutes {
		text += "\n" + minute.Start.Format(time.TimeOnly)
		for _, traffic := range minute.Traffic {
			text += fmt.Sprintf("\n  traffic %+v", traffic)
			if traffic.Tunnel != nil {
				text += fmt.Sprintf(" tunnel %+v", *traffic.Tunnel)
			}
		}
		for _, destination := range minute.Destinations {
			text += fmt.Sprintf("\n  destination %+v", destination)
		}
	}
	return text
}
