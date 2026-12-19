package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/desruc/wayout/internal/conntrack"
)

type Minute struct {
	Start        time.Time
	Routes       []RouteSnapshot
	Traffic      []Traffic
	Destinations []Destination
}

type Traffic struct {
	ContainerName    string
	ReceivedBytes    uint64
	TransmittedBytes uint64
	Tunnel           *TunnelTraffic
}

type TunnelTraffic struct {
	ReceivedBytes    uint64
	TransmittedBytes uint64
}

type Destination struct {
	ContainerName   string
	Protocol        conntrack.Protocol
	Address         netip.AddrPort
	ConnectionCount int
}

func (store *Store) WriteMinute(ctx context.Context, minute Minute) (err error) {
	transaction, err := store.database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if rollbackErr := transaction.Rollback(); !errors.Is(rollbackErr, sql.ErrTxDone) {
			err = errors.Join(err, rollbackErr)
		}
	}()

	minuteSecond := minute.Start.Unix()
	containerIDs := map[string]int64{}
	for _, routeSnapshot := range minute.Routes {
		if err := writeRoute(ctx, transaction, containerIDs, minuteSecond, routeSnapshot); err != nil {
			return err
		}
	}
	for _, traffic := range minute.Traffic {
		containerID, err := lookUpContainerID(ctx, transaction, containerIDs, traffic.ContainerName)
		if err != nil {
			return err
		}
		var tunnelReceivedBytes, tunnelTransmittedBytes any
		if traffic.Tunnel != nil {
			tunnelReceivedBytes, tunnelTransmittedBytes = traffic.Tunnel.ReceivedBytes, traffic.Tunnel.TransmittedBytes
		}
		if _, err := transaction.ExecContext(ctx, trafficInsertion, containerID, minuteSecond, traffic.ReceivedBytes, traffic.TransmittedBytes, tunnelReceivedBytes, tunnelTransmittedBytes); err != nil {
			return fmt.Errorf("write the traffic of container %s: %w", traffic.ContainerName, err)
		}
	}
	proxiedContainerIDs := map[int64]bool{}
	for _, destination := range minute.Destinations {
		containerID, err := lookUpContainerID(ctx, transaction, containerIDs, destination.ContainerName)
		if err != nil {
			return err
		}
		proxied, looked := proxiedContainerIDs[containerID]
		if !looked {
			if err := transaction.QueryRowContext(ctx, proxiedMinuteQuery, containerID, minuteSecond).Scan(&proxied); err != nil {
				return fmt.Errorf("look up the route of container %s: %w", destination.ContainerName, err)
			}
			proxiedContainerIDs[containerID] = proxied
		}
		address, port := destination.Address.Addr().String(), destination.Address.Port()
		if _, err := transaction.ExecContext(ctx, destinationInsertion, containerID, minuteSecond, string(destination.Protocol), address, port, destination.ConnectionCount); err != nil {
			return fmt.Errorf("write a destination of container %s: %w", destination.ContainerName, err)
		}
		proxiedConnectionCount := 0
		if proxied {
			proxiedConnectionCount = destination.ConnectionCount
		}
		if _, err := transaction.ExecContext(ctx, dayTotalsInsertion, containerID, string(destination.Protocol), address, port, minuteSecond-minuteSecond%secondsPerDay, destination.ConnectionCount, proxiedConnectionCount); err != nil {
			return fmt.Errorf("add a destination of container %s to its day: %w", destination.ContainerName, err)
		}
	}
	return transaction.Commit()
}

const trafficInsertion = `
INSERT INTO traffic_minute (container_id, minute, received_bytes, transmitted_bytes, tunnel_received_bytes, tunnel_transmitted_bytes)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (container_id, minute) DO UPDATE SET
	received_bytes = received_bytes + excluded.received_bytes,
	transmitted_bytes = transmitted_bytes + excluded.transmitted_bytes,
	tunnel_received_bytes = coalesce(tunnel_received_bytes + excluded.tunnel_received_bytes, tunnel_received_bytes, excluded.tunnel_received_bytes),
	tunnel_transmitted_bytes = coalesce(tunnel_transmitted_bytes + excluded.tunnel_transmitted_bytes, tunnel_transmitted_bytes, excluded.tunnel_transmitted_bytes)`

const destinationInsertion = `
INSERT INTO connections_minute (container_id, minute, protocol, destination_address, destination_port, connection_count)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (container_id, minute, protocol, destination_address, destination_port) DO UPDATE SET
	connection_count = connection_count + excluded.connection_count`

const proxiedMinuteQuery = "SELECT EXISTS (SELECT 1 FROM route_snapshots WHERE container_id = ? AND observed_at = ? AND kind IN ('proxy', 'possible_proxy'))"

const secondsPerDay = int64(24 * time.Hour / time.Second)

const dayTotalsInsertion = `
INSERT INTO connections_day (container_id, protocol, destination_address, destination_port, day, connection_minutes, proxied_connection_minutes)
VALUES (?, ?, ?, ?, ?, ?, ?)` + dayTotalsUpsert

const dayTotalsFromMinutes = `
INSERT INTO connections_day (container_id, protocol, destination_address, destination_port, day, connection_minutes, proxied_connection_minutes)
SELECT connection.container_id, connection.protocol, connection.destination_address, connection.destination_port, connection.minute - connection.minute % 86400,
	connection.connection_count, CASE WHEN route.kind IN ('proxy', 'possible_proxy') THEN connection.connection_count ELSE 0 END
FROM connections_minute AS connection
LEFT JOIN route_snapshots AS route ON route.container_id = connection.container_id AND route.observed_at = connection.minute`

const dayTotalsUpsert = `
ON CONFLICT (container_id, protocol, destination_address, destination_port, day) DO UPDATE SET
	connection_minutes = connection_minutes + excluded.connection_minutes,
	proxied_connection_minutes = proxied_connection_minutes + excluded.proxied_connection_minutes`

func lookUpContainerID(ctx context.Context, transaction *sql.Tx, containerIDs map[string]int64, containerName string) (int64, error) {
	if containerID, found := containerIDs[containerName]; found {
		return containerID, nil
	}
	if _, err := transaction.ExecContext(ctx, "INSERT INTO containers (name) VALUES (?) ON CONFLICT (name) DO NOTHING", containerName); err != nil {
		return 0, fmt.Errorf("add container %s: %w", containerName, err)
	}
	var containerID int64
	if err := transaction.QueryRowContext(ctx, "SELECT id FROM containers WHERE name = ?", containerName).Scan(&containerID); err != nil {
		return 0, fmt.Errorf("look up container %s: %w", containerName, err)
	}
	containerIDs[containerName] = containerID
	return containerID, nil
}
