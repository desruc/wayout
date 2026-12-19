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
	ProxyVerdict           string
}

type ObservedRoute struct {
	ObservedAt time.Time
	RouteSnapshot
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
		var namespaceContainerID, proxyAddress, proxyContainerID, proxyVerdict any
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
		if routeSnapshot.ProxyVerdict != "" {
			proxyVerdict = routeSnapshot.ProxyVerdict
		}
		if _, err := transaction.ExecContext(ctx, routeInsertion, containerID, observedAt.Unix(), routeSnapshot.Kind, namespaceContainerID, proxyAddress, proxyContainerID, proxyVerdict); err != nil {
			return fmt.Errorf("write the route of container %s: %w", routeSnapshot.ContainerName, err)
		}
	}
	return transaction.Commit()
}

func (store *Store) CurrentRoutes(ctx context.Context) ([]ObservedRoute, error) {
	rows, err := store.database.QueryContext(ctx, currentRoutesQuery)
	if err != nil {
		return nil, fmt.Errorf("read the current routes: %w", err)
	}
	observedRoutes, err := scanObservedRoutes(rows)
	if err != nil {
		return nil, fmt.Errorf("read the current routes: %w", err)
	}
	return observedRoutes, nil
}

func (store *Store) LatestRoutes(ctx context.Context, from, to time.Time) ([]ObservedRoute, error) {
	rows, err := store.database.QueryContext(ctx, latestRoutesQuery, from.Unix(), to.Unix())
	if err != nil {
		return nil, fmt.Errorf("read the latest routes: %w", err)
	}
	observedRoutes, err := scanObservedRoutes(rows)
	if err != nil {
		return nil, fmt.Errorf("read the latest routes: %w", err)
	}
	return observedRoutes, nil
}

const routeInsertion = `
INSERT INTO route_snapshots (container_id, observed_at, kind, namespace_container_id, proxy_address, proxy_container_id, proxy_verdict)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (container_id, observed_at) DO UPDATE SET
	kind = excluded.kind,
	namespace_container_id = excluded.namespace_container_id,
	proxy_address = excluded.proxy_address,
	proxy_container_id = excluded.proxy_container_id,
	proxy_verdict = excluded.proxy_verdict`

const observedRouteColumns = `
SELECT container.name, route.observed_at, route.kind, namespace.name, route.proxy_address, proxy.name, route.proxy_verdict
FROM containers AS container
CROSS JOIN route_snapshots AS route ON route.container_id = container.id
LEFT JOIN containers AS namespace ON namespace.id = route.namespace_container_id
LEFT JOIN containers AS proxy ON proxy.id = route.proxy_container_id`

const currentRoutesQuery = observedRouteColumns + `
WHERE route.observed_at = (SELECT max((SELECT max(observed_at) FROM route_snapshots WHERE container_id = containers.id)) FROM containers)
ORDER BY container.name`

const latestRoutesQuery = observedRouteColumns + `
WHERE route.observed_at = (SELECT max(observed_at) FROM route_snapshots WHERE container_id = container.id AND observed_at >= ? AND observed_at < ?)
ORDER BY container.name`

func scanObservedRoutes(rows *sql.Rows) ([]ObservedRoute, error) {
	defer func() { _ = rows.Close() }()
	var observedRoutes []ObservedRoute
	for rows.Next() {
		var observedSecond int64
		var namespaceContainerName, proxyAddress, proxyContainerName, proxyVerdict sql.NullString
		observedRoute := ObservedRoute{}
		if err := rows.Scan(&observedRoute.ContainerName, &observedSecond, &observedRoute.Kind, &namespaceContainerName, &proxyAddress, &proxyContainerName, &proxyVerdict); err != nil {
			return nil, err
		}
		observedRoute.ObservedAt = time.Unix(observedSecond, 0).UTC()
		observedRoute.NamespaceContainerName = namespaceContainerName.String
		observedRoute.ProxyContainerName = proxyContainerName.String
		observedRoute.ProxyVerdict = proxyVerdict.String
		if proxyAddress.Valid {
			var err error
			if observedRoute.ProxyAddress, err = netip.ParseAddrPort(proxyAddress.String); err != nil {
				return nil, err
			}
		}
		observedRoutes = append(observedRoutes, observedRoute)
	}
	return observedRoutes, rows.Err()
}
