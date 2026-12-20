package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

var ErrUnknownContainer = errors.New("no container by that name has been recorded")

type TrafficBucket struct {
	Start   time.Time
	Traffic *Traffic
}

func (store *Store) ContainerTraffic(ctx context.Context, containerName string, from, to time.Time, bucketLength time.Duration) ([]TrafficBucket, error) {
	var containerID int64
	err := store.database.QueryRowContext(ctx, "SELECT id FROM containers WHERE name = ?", containerName).Scan(&containerID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUnknownContainer
	}
	if err != nil {
		return nil, fmt.Errorf("read the traffic of container %s: %w", containerName, err)
	}

	buckets := make([]TrafficBucket, to.Sub(from)/bucketLength)
	for bucketIndex := range buckets {
		buckets[bucketIndex].Start = from.Add(time.Duration(bucketIndex) * bucketLength)
	}
	end := from.Add(time.Duration(len(buckets)) * bucketLength)
	rows, err := store.database.QueryContext(ctx, trafficInRangeQuery, containerID, from.Unix(), end.Unix())
	if err != nil {
		return nil, fmt.Errorf("read the traffic of container %s: %w", containerName, err)
	}
	defer func() { _ = rows.Close() }()
	bucketSeconds := int64(bucketLength / time.Second)
	for rows.Next() {
		var minuteSecond int64
		var minuteTraffic Traffic
		var tunnelReceivedBytes, tunnelTransmittedBytes sql.Null[uint64]
		if err := rows.Scan(&minuteSecond, &minuteTraffic.ReceivedBytes, &minuteTraffic.TransmittedBytes, &tunnelReceivedBytes, &tunnelTransmittedBytes); err != nil {
			return nil, fmt.Errorf("read the traffic of container %s: %w", containerName, err)
		}
		bucket := &buckets[(minuteSecond-from.Unix())/bucketSeconds]
		if bucket.Traffic == nil {
			bucket.Traffic = &Traffic{ContainerName: containerName}
		}
		bucket.Traffic.ReceivedBytes += minuteTraffic.ReceivedBytes
		bucket.Traffic.TransmittedBytes += minuteTraffic.TransmittedBytes
		if tunnelReceivedBytes.Valid {
			if bucket.Traffic.Tunnel == nil {
				bucket.Traffic.Tunnel = &TunnelTraffic{}
			}
			bucket.Traffic.Tunnel.ReceivedBytes += tunnelReceivedBytes.V
			bucket.Traffic.Tunnel.TransmittedBytes += tunnelTransmittedBytes.V
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the traffic of container %s: %w", containerName, err)
	}
	return buckets, nil
}

const trafficInRangeQuery = `
SELECT minute, received_bytes, transmitted_bytes, tunnel_received_bytes, tunnel_transmitted_bytes
FROM traffic_minute
WHERE container_id = ? AND minute >= ? AND minute < ?`
