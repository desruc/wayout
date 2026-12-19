package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"time"
)

type RouteSnapshot struct {
	ContainerName          string
	Kind                   string
	NamespaceContainerName string
	ProxyAddress           netip.AddrPort
	ProxyContainerName     string
}

func (store *Store) WriteRoutes(ctx context.Context, observedAt time.Time, routeSnapshots []RouteSnapshot) (err error) {
	transaction, err := store.database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if rollbackErr := transaction.Rollback(); !errors.Is(rollbackErr, sql.ErrTxDone) {
			err = errors.Join(err, rollbackErr)
		}
	}()

	containerIDs := map[string]int64{}
	for _, routeSnapshot := range routeSnapshots {
		containerID, err := lookUpContainerID(ctx, transaction, containerIDs, routeSnapshot.ContainerName)
		if err != nil {
			return err
		}
		var namespaceContainerID, proxyAddress, proxyContainerID any
		if routeSnapshot.NamespaceContainerName != "" {
			if namespaceContainerID, err = lookUpContainerID(ctx, transaction, containerIDs, routeSnapshot.NamespaceContainerName); err != nil {
				return err
			}
		}
		if routeSnapshot.ProxyAddress.IsValid() {
			proxyAddress = routeSnapshot.ProxyAddress.String()
		}
		if routeSnapshot.ProxyContainerName != "" {
			if proxyContainerID, err = lookUpContainerID(ctx, transaction, containerIDs, routeSnapshot.ProxyContainerName); err != nil {
				return err
			}
		}
		if _, err := transaction.ExecContext(ctx, routeInsertion, containerID, observedAt.Unix(), routeSnapshot.Kind, namespaceContainerID, proxyAddress, proxyContainerID); err != nil {
			return fmt.Errorf("write the route of container %s: %w", routeSnapshot.ContainerName, err)
		}
	}
	return transaction.Commit()
}

const routeInsertion = `
INSERT INTO route_snapshots (container_id, observed_at, kind, namespace_container_id, proxy_address, proxy_container_id)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (container_id, observed_at) DO UPDATE SET
	kind = excluded.kind,
	namespace_container_id = excluded.namespace_container_id,
	proxy_address = excluded.proxy_address,
	proxy_container_id = excluded.proxy_container_id`
