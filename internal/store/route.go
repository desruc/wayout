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
	ObservedAt      time.Time
	ProxyLastUsedAt time.Time
	RouteSnapshot
}

type RememberedProxy struct {
	ClientContainerName string
	ProxyContainerName  string
	ProxyAddress        netip.AddrPort
}

func (store *Store) CurrentRoutes(ctx context.Context) ([]ObservedRoute, error) {
	rows, err := store.database.QueryContext(ctx, currentRoutesQuery)
	if err != nil {
		return nil, fmt.Errorf("read the current routes: %w", err)
	}
	observedRoutes, err := store.observedRoutes(ctx, rows)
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
	observedRoutes, err := store.observedRoutes(ctx, rows)
	if err != nil {
		return nil, fmt.Errorf("read the latest routes: %w", err)
	}
	return observedRoutes, nil
}

func (store *Store) RememberedProxies(ctx context.Context, asOf time.Time) ([]RememberedProxy, error) {
	rows, err := store.database.QueryContext(ctx, lastConfirmedProxiesQuery, asOf.Add(-proxyMemory).Unix(), asOf.Unix())
	if err != nil {
		return nil, fmt.Errorf("read the remembered proxies: %w", err)
	}
	confirmedProxies, err := scanConfirmedProxies(rows)
	if err != nil {
		return nil, fmt.Errorf("read the remembered proxies: %w", err)
	}
	var rememberedProxies []RememberedProxy
	for _, confirmedProxy := range confirmedProxies {
		lastUse, err := store.lastProxyUse(ctx, confirmedProxy.ClientContainerName, confirmedProxy.ProxyAddress, asOf)
		if err != nil {
			return nil, fmt.Errorf("read the remembered proxies: %w", err)
		}
		if lastUse != nil && (lastUse.routeKind != "direct" || lastUse.usedAt.Before(confirmedProxy.confirmedAt)) {
			rememberedProxies = append(rememberedProxies, confirmedProxy.RememberedProxy)
		}
	}
	return rememberedProxies, nil
}

const proxyMemory = 24 * time.Hour

const routeInsertion = `
INSERT INTO route_snapshots (container_id, observed_at, kind, namespace_container_id, proxy_address, proxy_container_id, proxy_verdict)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (container_id, observed_at) DO NOTHING`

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

const lastConfirmedProxiesQuery = `
SELECT container.name, proxy.name, route.proxy_address, route.observed_at
FROM containers AS container
CROSS JOIN route_snapshots AS route ON route.container_id = container.id
JOIN containers AS proxy ON proxy.id = route.proxy_container_id
WHERE route.proxy_verdict = 'proxy' AND route.observed_at = (
	SELECT max(observed_at) FROM route_snapshots
	WHERE container_id = container.id AND observed_at >= ? AND observed_at <= ? AND (proxy_verdict = 'proxy' OR kind IN ('vpn', 'shared_namespace')))
ORDER BY container.name`

const lastProxyUseQuery = `
SELECT route.observed_at, route.kind
FROM route_snapshots AS route
WHERE route.container_id = (SELECT id FROM containers WHERE name = ?) AND route.observed_at >= ? AND route.observed_at <= ?
	AND EXISTS (
		SELECT 1 FROM connections_minute
		WHERE container_id = route.container_id AND minute = route.observed_at AND protocol = 'tcp' AND destination_address = ? AND destination_port = ?)
ORDER BY route.observed_at DESC
LIMIT 1`

type confirmedProxy struct {
	RememberedProxy
	confirmedAt time.Time
}

type proxyUse struct {
	usedAt    time.Time
	routeKind string
}

func (store *Store) observedRoutes(ctx context.Context, rows *sql.Rows) ([]ObservedRoute, error) {
	observedRoutes, err := scanObservedRoutes(rows)
	if err != nil {
		return nil, err
	}
	for routeIndex := range observedRoutes {
		observedRoute := &observedRoutes[routeIndex]
		if !observedRoute.ProxyAddress.IsValid() {
			continue
		}
		lastUse, err := store.lastProxyUse(ctx, observedRoute.ContainerName, observedRoute.ProxyAddress, observedRoute.ObservedAt)
		if err != nil {
			return nil, err
		}
		if lastUse != nil {
			observedRoute.ProxyLastUsedAt = lastUse.usedAt
		}
	}
	return observedRoutes, nil
}

func (store *Store) lastProxyUse(ctx context.Context, clientContainerName string, proxyAddress netip.AddrPort, asOf time.Time) (*proxyUse, error) {
	var usedSecond int64
	var lastUse proxyUse
	err := store.database.QueryRowContext(ctx, lastProxyUseQuery, clientContainerName, asOf.Add(-proxyMemory).Unix(), asOf.Unix(), proxyAddress.Addr().String(), proxyAddress.Port()).Scan(&usedSecond, &lastUse.routeKind)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find when container %s last used its proxy: %w", clientContainerName, err)
	}
	lastUse.usedAt = time.Unix(usedSecond, 0).UTC()
	return &lastUse, nil
}

func scanConfirmedProxies(rows *sql.Rows) ([]confirmedProxy, error) {
	defer func() { _ = rows.Close() }()
	var confirmedProxies []confirmedProxy
	for rows.Next() {
		var confirmed confirmedProxy
		var proxyAddress string
		var confirmedSecond int64
		if err := rows.Scan(&confirmed.ClientContainerName, &confirmed.ProxyContainerName, &proxyAddress, &confirmedSecond); err != nil {
			return nil, err
		}
		var err error
		if confirmed.ProxyAddress, err = netip.ParseAddrPort(proxyAddress); err != nil {
			return nil, err
		}
		confirmed.confirmedAt = time.Unix(confirmedSecond, 0).UTC()
		confirmedProxies = append(confirmedProxies, confirmed)
	}
	return confirmedProxies, rows.Err()
}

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

func writeRoute(ctx context.Context, transaction *sql.Tx, containerIDs map[string]int64, minuteSecond int64, routeSnapshot RouteSnapshot) error {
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
	if _, err := transaction.ExecContext(ctx, routeInsertion, containerID, minuteSecond, routeSnapshot.Kind, namespaceContainerID, proxyAddress, proxyContainerID, proxyVerdict); err != nil {
		return fmt.Errorf("write the route of container %s: %w", routeSnapshot.ContainerName, err)
	}
	return nil
}
