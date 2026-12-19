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
	for _, destination := range minute.Destinations {
		containerID, err := lookUpContainerID(ctx, transaction, containerIDs, destination.ContainerName)
		if err != nil {
			return err
		}
		if _, err := transaction.ExecContext(ctx, destinationInsertion, containerID, minuteSecond, string(destination.Protocol), destination.Address.Addr().String(), destination.Address.Port(), destination.ConnectionCount); err != nil {
			return fmt.Errorf("write a destination of container %s: %w", destination.ContainerName, err)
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
