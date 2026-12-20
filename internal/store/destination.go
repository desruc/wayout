package store

import (
	"cmp"
	"context"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"github.com/desruc/wayout/internal/conntrack"
	"github.com/desruc/wayout/internal/ipclass"
)

type DestinationSummary struct {
	ContainerName      string
	TopDestinations    []Destination
	DestinationCount   int
	ConnectionMinutes  int
	BypassDestinations int
}

func (store *Store) SummariseDestinations(ctx context.Context, from, to time.Time, topDestinationLimit int, proxyEndpoints map[string]netip.AddrPort) ([]DestinationSummary, error) {
	containers, err := store.containers(ctx)
	if err != nil {
		return nil, fmt.Errorf("summarise the destinations: %w", err)
	}
	period := splitIntoDays(from.Unix(), to.Unix())
	var summaries []DestinationSummary
	for _, container := range containers {
		summary, err := store.summariseContainerDestinations(ctx, container, period, topDestinationLimit, proxyEndpoints[container.name])
		if err != nil {
			return nil, fmt.Errorf("summarise the destinations of container %s: %w", container.name, err)
		}
		if summary.DestinationCount > 0 {
			summaries = append(summaries, summary)
		}
	}
	return summaries, nil
}

type storedContainer struct {
	id   int64
	name string
}

type secondRange struct {
	start, end int64
}

type splitPeriod struct {
	partialDays []secondRange
	wholeDays   secondRange
}

type destinationKey struct {
	protocol string
	address  string
	port     uint16
}

type destinationTotals struct {
	connectionMinutes        int
	proxiedConnectionMinutes int
}

func splitIntoDays(fromSecond, toSecond int64) splitPeriod {
	firstWholeDay := fromSecond + (secondsPerDay-fromSecond%secondsPerDay)%secondsPerDay
	endOfWholeDays := toSecond - toSecond%secondsPerDay
	if firstWholeDay >= endOfWholeDays {
		return splitPeriod{partialDays: []secondRange{{fromSecond, toSecond}}}
	}
	return splitPeriod{
		partialDays: []secondRange{{fromSecond, firstWholeDay}, {endOfWholeDays, toSecond}},
		wholeDays:   secondRange{firstWholeDay, endOfWholeDays},
	}
}

func (store *Store) containers(ctx context.Context) ([]storedContainer, error) {
	rows, err := store.database.QueryContext(ctx, "SELECT id, name FROM containers ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var containers []storedContainer
	for rows.Next() {
		var container storedContainer
		if err := rows.Scan(&container.id, &container.name); err != nil {
			return nil, err
		}
		containers = append(containers, container)
	}
	return containers, rows.Err()
}

func (store *Store) summariseContainerDestinations(ctx context.Context, container storedContainer, period splitPeriod, topDestinationLimit int, proxyEndpoint netip.AddrPort) (DestinationSummary, error) {
	partialDayTotals := map[destinationKey]destinationTotals{}
	for _, partialDay := range period.partialDays {
		if err := store.addMinuteTotals(ctx, partialDayTotals, container.id, partialDay); err != nil {
			return DestinationSummary{}, err
		}
	}

	summary := &destinationSummary{DestinationSummary: DestinationSummary{ContainerName: container.name}, topDestinationLimit: topDestinationLimit, proxyEndpoint: proxyEndpoint}
	if period.wholeDays.start < period.wholeDays.end {
		rows, err := store.database.QueryContext(ctx, dayTotalsQuery, container.id, period.wholeDays.start, period.wholeDays.end)
		if err != nil {
			return DestinationSummary{}, err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var key destinationKey
			var totals destinationTotals
			if err := rows.Scan(&key.protocol, &key.address, &key.port, &totals.connectionMinutes, &totals.proxiedConnectionMinutes); err != nil {
				return DestinationSummary{}, err
			}
			if partialTotals, found := partialDayTotals[key]; found {
				totals.connectionMinutes += partialTotals.connectionMinutes
				totals.proxiedConnectionMinutes += partialTotals.proxiedConnectionMinutes
				delete(partialDayTotals, key)
			}
			if err := summary.add(key, totals); err != nil {
				return DestinationSummary{}, err
			}
		}
		if err := rows.Err(); err != nil {
			return DestinationSummary{}, err
		}
	}
	for key, totals := range partialDayTotals {
		if err := summary.add(key, totals); err != nil {
			return DestinationSummary{}, err
		}
	}
	if summary.proxyDestination != nil && !slices.Contains(summary.TopDestinations, *summary.proxyDestination) {
		summary.TopDestinations = append(summary.TopDestinations, *summary.proxyDestination)
	}
	return summary.DestinationSummary, nil
}

func (store *Store) addMinuteTotals(ctx context.Context, totalsByDestination map[destinationKey]destinationTotals, containerID int64, minutes secondRange) error {
	if minutes.start >= minutes.end {
		return nil
	}
	proxiedMinutes, err := store.proxiedMinutes(ctx, containerID, minutes)
	if err != nil {
		return err
	}
	rows, err := store.database.QueryContext(ctx, connectionsInRangeQuery, containerID, minutes.start, minutes.end)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key destinationKey
		var minuteSecond int64
		var connectionCount int
		if err := rows.Scan(&minuteSecond, &key.protocol, &key.address, &key.port, &connectionCount); err != nil {
			return err
		}
		totals := totalsByDestination[key]
		totals.connectionMinutes += connectionCount
		if proxiedMinutes[minuteSecond] {
			totals.proxiedConnectionMinutes += connectionCount
		}
		totalsByDestination[key] = totals
	}
	return rows.Err()
}

func (store *Store) proxiedMinutes(ctx context.Context, containerID int64, minutes secondRange) (map[int64]bool, error) {
	rows, err := store.database.QueryContext(ctx, proxiedMinutesQuery, containerID, minutes.start, minutes.end)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	proxiedMinutes := map[int64]bool{}
	for rows.Next() {
		var minuteSecond int64
		if err := rows.Scan(&minuteSecond); err != nil {
			return nil, err
		}
		proxiedMinutes[minuteSecond] = true
	}
	return proxiedMinutes, rows.Err()
}

type destinationSummary struct {
	DestinationSummary
	topDestinationLimit int
	proxyEndpoint       netip.AddrPort
	proxyDestination    *Destination
}

func (summary *destinationSummary) add(key destinationKey, totals destinationTotals) error {
	address, err := netip.ParseAddr(key.address)
	if err != nil {
		return err
	}
	summary.DestinationCount++
	summary.ConnectionMinutes += totals.connectionMinutes
	if totals.proxiedConnectionMinutes > 0 && ipclass.IsPublic(address) {
		summary.BypassDestinations++
	}

	destination := Destination{
		ContainerName:   summary.ContainerName,
		Protocol:        conntrack.Protocol(key.protocol),
		Address:         netip.AddrPortFrom(address, key.port),
		ConnectionCount: totals.connectionMinutes,
	}
	if destination.Protocol == conntrack.ProtocolTCP && destination.Address == summary.proxyEndpoint {
		summary.proxyDestination = &destination
	}
	position, _ := slices.BinarySearchFunc(summary.TopDestinations, destination, compareByConnectionCount)
	if position < summary.topDestinationLimit {
		summary.TopDestinations = slices.Insert(summary.TopDestinations, position, destination)
		summary.TopDestinations = summary.TopDestinations[:min(len(summary.TopDestinations), summary.topDestinationLimit)]
	}
	return nil
}

func compareByConnectionCount(a, b Destination) int {
	return cmp.Or(cmp.Compare(b.ConnectionCount, a.ConnectionCount), a.Address.Compare(b.Address), cmp.Compare(a.Protocol, b.Protocol))
}

const connectionsInRangeQuery = `
SELECT minute, protocol, destination_address, destination_port, connection_count
FROM connections_minute
WHERE container_id = ? AND minute >= ? AND minute < ?`

const proxiedMinutesQuery = `
SELECT observed_at
FROM route_snapshots
WHERE container_id = ? AND observed_at >= ? AND observed_at < ? AND kind IN ('proxy', 'possible_proxy')`

const dayTotalsQuery = `
SELECT protocol, destination_address, destination_port, sum(connection_minutes), sum(proxied_connection_minutes)
FROM connections_day
WHERE container_id = ? AND day >= ? AND day < ?
GROUP BY protocol, destination_address, destination_port`
