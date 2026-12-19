package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/netip"
	"time"
)

type ExitIPCheck struct {
	CheckedAt    time.Time
	ProxyAddress netip.AddrPort
	ExitAddress  netip.Addr
}

func (store *Store) WriteExitIPCheck(ctx context.Context, check ExitIPCheck) error {
	routeKind, proxyAddress := "direct", any(nil)
	if check.ProxyAddress.IsValid() {
		routeKind, proxyAddress = "proxy", check.ProxyAddress.String()
	}
	var exitAddress any
	if check.ExitAddress.IsValid() {
		exitAddress = check.ExitAddress.String()
	}
	if _, err := store.database.ExecContext(ctx, "INSERT INTO exit_ip_checks (checked_at, route_kind, proxy_address, exit_address) VALUES (?, ?, ?, ?)", check.CheckedAt.Unix(), routeKind, proxyAddress, exitAddress); err != nil {
		return fmt.Errorf("write an exit-IP check: %w", err)
	}
	return nil
}

func (store *Store) LatestExitIPChecks(ctx context.Context) ([]ExitIPCheck, error) {
	rows, err := store.database.QueryContext(ctx, latestExitIPChecksQuery)
	if err != nil {
		return nil, fmt.Errorf("read the latest exit-IP checks: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var checks []ExitIPCheck
	for rows.Next() {
		var checkedSecond int64
		var proxyAddress, exitAddress sql.NullString
		if err := rows.Scan(&checkedSecond, &proxyAddress, &exitAddress); err != nil {
			return nil, fmt.Errorf("read the latest exit-IP checks: %w", err)
		}
		check := ExitIPCheck{CheckedAt: time.Unix(checkedSecond, 0).UTC()}
		if proxyAddress.Valid {
			if check.ProxyAddress, err = netip.ParseAddrPort(proxyAddress.String); err != nil {
				return nil, fmt.Errorf("read the latest exit-IP checks: %w", err)
			}
		}
		if exitAddress.Valid {
			if check.ExitAddress, err = netip.ParseAddr(exitAddress.String); err != nil {
				return nil, fmt.Errorf("read the latest exit-IP checks: %w", err)
			}
		}
		checks = append(checks, check)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the latest exit-IP checks: %w", err)
	}
	return checks, nil
}

// SQLite takes the bare columns of an aggregate query with a single max()
// from the row that has the maximum: https://sqlite.org/lang_select.html#bareagg
const latestExitIPChecksQuery = `
SELECT max(checked_at), proxy_address, exit_address
FROM exit_ip_checks
WHERE route_kind IN ('direct', 'proxy')
GROUP BY route_kind, proxy_address
ORDER BY route_kind, proxy_address`
