package store

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"time"

	"github.com/desruc/wayout/internal/conntrack"
	"github.com/desruc/wayout/internal/ipclass"
)

func (store *Store) TopDestinations(ctx context.Context, from, to time.Time, limitPerContainer int) ([]Destination, error) {
	rows, err := store.database.QueryContext(ctx, destinationsInRangeQuery, from.Unix(), to.Unix())
	if err != nil {
		return nil, fmt.Errorf("read the top destinations: %w", err)
	}
	defer func() { _ = rows.Close() }()

	connectionCounts := map[storedDestination]int{}
	for rows.Next() {
		var destination storedDestination
		var connectionCount int
		if err := rows.Scan(&destination.containerName, &destination.protocol, &destination.address, &destination.port, &connectionCount); err != nil {
			return nil, fmt.Errorf("read the top destinations: %w", err)
		}
		connectionCounts[destination] += connectionCount
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the top destinations: %w", err)
	}

	destinationsByContainer := map[string][]Destination{}
	for destination, connectionCount := range connectionCounts {
		address, err := netip.ParseAddr(destination.address)
		if err != nil {
			return nil, fmt.Errorf("read the top destinations: %w", err)
		}
		destinationsByContainer[destination.containerName] = append(destinationsByContainer[destination.containerName], Destination{
			ContainerName:   destination.containerName,
			Protocol:        conntrack.Protocol(destination.protocol),
			Address:         netip.AddrPortFrom(address, destination.port),
			ConnectionCount: connectionCount,
		})
	}
	var topDestinations []Destination
	for _, containerName := range slices.Sorted(maps.Keys(destinationsByContainer)) {
		containerDestinations := destinationsByContainer[containerName]
		slices.SortFunc(containerDestinations, func(a, b Destination) int {
			return cmp.Or(cmp.Compare(b.ConnectionCount, a.ConnectionCount), a.Address.Compare(b.Address), cmp.Compare(a.Protocol, b.Protocol))
		})
		topDestinations = append(topDestinations, containerDestinations[:min(limitPerContainer, len(containerDestinations))]...)
	}
	return topDestinations, nil
}

type storedDestination struct {
	containerName string
	protocol      string
	address       string
	port          uint16
}

func (store *Store) BypassConnectionCounts(ctx context.Context, from, to time.Time) (map[string]int, error) {
	rows, err := store.database.QueryContext(ctx, proxiedDestinationsQuery, from.Unix(), to.Unix())
	if err != nil {
		return nil, fmt.Errorf("read the bypass connections: %w", err)
	}
	defer func() { _ = rows.Close() }()

	bypassConnectionCounts := map[string]int{}
	for rows.Next() {
		var containerName, address string
		var connectionCount int
		if err := rows.Scan(&containerName, &address, &connectionCount); err != nil {
			return nil, fmt.Errorf("read the bypass connections: %w", err)
		}
		parsedAddress, err := netip.ParseAddr(address)
		if err != nil {
			return nil, fmt.Errorf("read the bypass connections: %w", err)
		}
		if ipclass.IsPublic(parsedAddress) {
			bypassConnectionCounts[containerName] += connectionCount
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the bypass connections: %w", err)
	}
	return bypassConnectionCounts, nil
}

const destinationsInRangeQuery = `
SELECT container.name, connection.protocol, connection.destination_address, connection.destination_port, connection.connection_count
FROM containers AS container
CROSS JOIN connections_minute AS connection ON connection.container_id = container.id
WHERE connection.minute >= ? AND connection.minute < ?`

const proxiedDestinationsQuery = `
SELECT container.name, connection.destination_address, sum(connection.connection_count)
FROM route_snapshots AS route
CROSS JOIN connections_minute AS connection ON connection.container_id = route.container_id AND connection.minute = route.observed_at
JOIN containers AS container ON container.id = route.container_id
WHERE route.container_id IN (SELECT id FROM containers) AND route.observed_at >= ? AND route.observed_at < ?
	AND route.kind IN ('proxy', 'possible_proxy')
GROUP BY route.container_id, connection.destination_address`
