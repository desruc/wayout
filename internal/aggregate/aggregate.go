package aggregate

import (
	"cmp"
	"math"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/desruc/wayout/internal/attribution"
	"github.com/desruc/wayout/internal/conntrack"
	"github.com/desruc/wayout/internal/inventory"
	"github.com/desruc/wayout/internal/netdev"
	"github.com/desruc/wayout/internal/store"
)

const HostContainerName = "(host)"

type Sample struct {
	Time                  time.Time
	InterfacesByNamespace map[inventory.Namespace][]netdev.Interface
	Connections           []attribution.Connection
}

type Aggregator struct {
	interfaceCounters map[interfaceKey]netdev.Interface
	minutes           map[int64]*minuteTotals
}

func New() *Aggregator {
	return &Aggregator{
		interfaceCounters: map[interfaceKey]netdev.Interface{},
		minutes:           map[int64]*minuteTotals{},
	}
}

func (aggregator *Aggregator) Add(sample Sample) {
	minuteSecond := sample.Time.Truncate(time.Minute).Unix()
	for namespace, interfaces := range sample.InterfacesByNamespace {
		if namespace.Kind == inventory.OwnNamespace {
			aggregator.addTraffic(minuteSecond, namespace.Owner, interfaces)
		}
	}
	for _, connection := range sample.Connections {
		key := connectionKey{containerName: recordedContainerName(connection), protocol: connection.Protocol, tuple: connection.Original}
		aggregator.minute(minuteSecond).connections[key] = struct{}{}
	}
}

func (aggregator *Aggregator) TakeCompletedMinutes(now time.Time) []store.Minute {
	return aggregator.takeMinutesBefore(now.Truncate(time.Minute).Unix())
}

func (aggregator *Aggregator) TakeAllMinutes() []store.Minute {
	return aggregator.takeMinutesBefore(math.MaxInt64)
}

type interfaceKey struct {
	containerName string
	interfaceName string
}

type connectionKey struct {
	containerName string
	protocol      conntrack.Protocol
	tuple         conntrack.Tuple
}

type destinationKey struct {
	containerName string
	protocol      conntrack.Protocol
	address       netip.AddrPort
}

type minuteTotals struct {
	traffic     map[string]*store.Traffic
	connections map[connectionKey]struct{}
}

func (aggregator *Aggregator) takeMinutesBefore(cutoffSecond int64) []store.Minute {
	var minutes []store.Minute
	for minuteSecond, totals := range aggregator.minutes {
		if minuteSecond >= cutoffSecond {
			continue
		}
		minutes = append(minutes, totals.rows(time.Unix(minuteSecond, 0).UTC()))
		delete(aggregator.minutes, minuteSecond)
	}
	slices.SortFunc(minutes, func(a, b store.Minute) int { return a.Start.Compare(b.Start) })
	return minutes
}

func (aggregator *Aggregator) minute(minuteSecond int64) *minuteTotals {
	totals, found := aggregator.minutes[minuteSecond]
	if !found {
		totals = &minuteTotals{traffic: map[string]*store.Traffic{}, connections: map[connectionKey]struct{}{}}
		aggregator.minutes[minuteSecond] = totals
	}
	return totals
}

func (aggregator *Aggregator) addTraffic(minuteSecond int64, containerName string, interfaces []netdev.Interface) {
	for _, current := range interfaces {
		if current.Name == "lo" {
			continue
		}
		key := interfaceKey{containerName: containerName, interfaceName: current.Name}
		previous, seen := aggregator.interfaceCounters[key]
		aggregator.interfaceCounters[key] = current
		if !seen {
			continue
		}

		receivedBytes, transmittedBytes := counterDeltas(previous, current)
		totals := aggregator.minute(minuteSecond)
		traffic, found := totals.traffic[containerName]
		if !found {
			traffic = &store.Traffic{ContainerName: containerName}
			totals.traffic[containerName] = traffic
		}
		if !current.IsTunnel() {
			traffic.ReceivedBytes += receivedBytes
			traffic.TransmittedBytes += transmittedBytes
			continue
		}
		if traffic.Tunnel == nil {
			traffic.Tunnel = &store.TunnelTraffic{}
		}
		traffic.Tunnel.ReceivedBytes += receivedBytes
		traffic.Tunnel.TransmittedBytes += transmittedBytes
	}
}

func counterDeltas(previous, current netdev.Interface) (receivedBytes, transmittedBytes uint64) {
	if current.ReceivedBytes < previous.ReceivedBytes || current.TransmittedBytes < previous.TransmittedBytes {
		return current.ReceivedBytes, current.TransmittedBytes
	}
	return current.ReceivedBytes - previous.ReceivedBytes, current.TransmittedBytes - previous.TransmittedBytes
}

func recordedContainerName(connection attribution.Connection) string {
	namespace := connection.Namespace
	if connection.Direction == attribution.IncomingFromContainer {
		namespace = connection.Client
	}
	if namespace.Kind == inventory.HostNamespace {
		return HostContainerName
	}
	return namespace.Owner
}

func (totals *minuteTotals) rows(minuteStart time.Time) store.Minute {
	minute := store.Minute{Start: minuteStart}
	for _, traffic := range totals.traffic {
		minute.Traffic = append(minute.Traffic, *traffic)
	}
	slices.SortFunc(minute.Traffic, func(a, b store.Traffic) int { return strings.Compare(a.ContainerName, b.ContainerName) })

	connectionCounts := map[destinationKey]int{}
	for key := range totals.connections {
		connectionCounts[destinationKey{containerName: key.containerName, protocol: key.protocol, address: key.tuple.Destination}]++
	}
	for key, connectionCount := range connectionCounts {
		minute.Destinations = append(minute.Destinations, store.Destination{
			ContainerName:   key.containerName,
			Protocol:        key.protocol,
			Address:         key.address,
			ConnectionCount: connectionCount,
		})
	}
	slices.SortFunc(minute.Destinations, func(a, b store.Destination) int {
		return cmp.Or(
			strings.Compare(a.ContainerName, b.ContainerName),
			strings.Compare(string(a.Protocol), string(b.Protocol)),
			a.Address.Compare(b.Address),
		)
	})
	return minute
}
