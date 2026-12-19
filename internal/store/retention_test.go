package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

var retentionCutoff = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

func TestDeleteBeforeKeepsOnlyRecentRowsAndReferencedContainers(t *testing.T) {
	store := openStore(t, t.TempDir())
	containerIDs := insertContainers(t, store, "app-1", "app-2", "vpn-1", "vpn-2", "vpn-3", "removed")
	cutoffSecond := retentionCutoff.Unix()
	oldSeconds := []int64{cutoffSecond - 3*3600 + 120, cutoffSecond - 3600 - 60, cutoffSecond - 60}
	recentSeconds := []int64{cutoffSecond, cutoffSecond + 3600}

	for _, second := range slices.Concat(oldSeconds, recentSeconds) {
		insertMinuteRows(t, store, containerIDs["app-1"], second, "shared_namespace", containerIDs["vpn-1"])
		execute(t, store, "INSERT INTO exit_ip_checks (checked_at, route_kind, vpn_container_id, exit_address) VALUES (?, 'vpn', ?, '203.0.113.9')", second, containerIDs["vpn-2"])
	}
	for _, second := range recentSeconds {
		execute(t, store, "INSERT INTO route_snapshots (container_id, observed_at, kind, proxy_address, proxy_container_id) VALUES (?, ?, 'proxy', '172.18.0.5:8888', ?)", containerIDs["app-2"], second, containerIDs["vpn-3"])
	}
	for _, second := range oldSeconds {
		insertMinuteRows(t, store, containerIDs["vpn-1"], second, "vpn", nil)
		insertMinuteRows(t, store, containerIDs["vpn-2"], second, "vpn", nil)
		insertMinuteRows(t, store, containerIDs["vpn-3"], second, "vpn", nil)
		insertMinuteRows(t, store, containerIDs["removed"], second, "direct", nil)
	}

	if err := store.DeleteBefore(t.Context(), retentionCutoff); err != nil {
		t.Fatalf("DeleteBefore: %v", err)
	}

	for _, check := range []struct {
		query string
		want  []string
	}{
		{"SELECT name FROM containers ORDER BY name", []string{"app-1", "app-2", "vpn-1", "vpn-2", "vpn-3"}},
		{"SELECT container_id || '@' || minute FROM traffic_minute ORDER BY 1", recentRowKeys(containerIDs["app-1"], recentSeconds)},
		{"SELECT container_id || '@' || minute FROM connections_minute ORDER BY 1", recentRowKeys(containerIDs["app-1"], recentSeconds)},
		{"SELECT container_id || '@' || observed_at FROM route_snapshots ORDER BY 1", slices.Concat(recentRowKeys(containerIDs["app-1"], recentSeconds), recentRowKeys(containerIDs["app-2"], recentSeconds))},
		{"SELECT vpn_container_id || '@' || checked_at FROM exit_ip_checks ORDER BY 1", recentRowKeys(containerIDs["vpn-2"], recentSeconds)},
	} {
		if got := queryStrings(t, store, check.query); !slices.Equal(got, check.want) {
			t.Errorf("%s = %v, want %v", check.query, got, check.want)
		}
	}
}

func TestDeleteBeforeSkipsEmptyHoursBeforeTheCutoff(t *testing.T) {
	store := openStore(t, t.TempDir())
	containerID := insertContainers(t, store, "app-1")["app-1"]
	zeroTimeSecond := time.Time{}.Unix()
	insertMinuteRows(t, store, containerID, zeroTimeSecond, "direct", nil)
	execute(t, store, "INSERT INTO exit_ip_checks (checked_at, route_kind, exit_address) VALUES (?, 'direct', '203.0.113.9')", zeroTimeSecond)
	insertMinuteRows(t, store, containerID, retentionCutoff.Unix()-60, "direct", nil)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := store.DeleteBefore(ctx, retentionCutoff); err != nil {
		t.Fatalf("DeleteBefore with rows from year 1 and just before the cutoff: %v", err)
	}

	for _, table := range []string{"traffic_minute", "connections_minute", "route_snapshots", "exit_ip_checks"} {
		if rowCount := queryStrings(t, store, "SELECT count(*) FROM "+table); !slices.Equal(rowCount, []string{"0"}) {
			t.Errorf("%s has %v rows, want 0", table, rowCount)
		}
	}
}

func TestDeleteBeforeReleasesFreedSpace(t *testing.T) {
	store := openStore(t, t.TempDir())
	containerID := insertContainers(t, store, "app-1")["app-1"]
	execute(t, store, `
		WITH RECURSIVE row_numbers (row_number) AS (SELECT 0 UNION ALL SELECT row_number + 1 FROM row_numbers WHERE row_number < 199999)
		INSERT INTO connections_minute
		SELECT ?, ? - (row_number / 500 + 1) * 60, 'tcp', '198.51.100.7', row_number % 500 + 1, 1, 1000 FROM row_numbers`,
		containerID, retentionCutoff.Unix())
	pagesBefore := pragmaValue(t, store, "page_count")
	if pagesBefore <= 2*vacuumPagesPerStep {
		t.Fatalf("page_count = %d before deleting, want more than %d so releasing pages takes several steps", pagesBefore, 2*vacuumPagesPerStep)
	}

	if err := store.DeleteBefore(t.Context(), retentionCutoff); err != nil {
		t.Fatalf("DeleteBefore: %v", err)
	}

	if freePages := pragmaValue(t, store, "freelist_count"); freePages != 0 {
		t.Errorf("freelist_count = %d, want 0", freePages)
	}
	if pagesAfter := pragmaValue(t, store, "page_count"); pagesAfter > pagesBefore/10 {
		t.Errorf("page_count = %d after deleting every row, want at most a tenth of %d", pagesAfter, pagesBefore)
	}
}

func TestRetentionQueriesSeekEachContainerInsteadOfScanning(t *testing.T) {
	store := openStore(t, t.TempDir())
	largeTables := []string{"connections_minute", "traffic_minute", "route_snapshots"}

	for _, query := range append(slices.Clone(perContainerDeletions), oldestRecordedSecondQuery) {
		for _, planStep := range queryPlan(t, store, query) {
			for _, table := range largeTables {
				if strings.HasPrefix(planStep, "SCAN "+table) {
					t.Errorf("query plan for %q has %q, which reads every row of %s; keep the container_id condition so SQLite seeks each container's primary-key range", query, planStep, table)
				}
			}
		}
	}
}

func insertContainers(t *testing.T, store *Store, names ...string) map[string]int64 {
	t.Helper()
	containerIDs := map[string]int64{}
	for _, name := range names {
		result, err := store.database.Exec("INSERT INTO containers (name) VALUES (?)", name)
		if err != nil {
			t.Fatal(err)
		}
		if containerIDs[name], err = result.LastInsertId(); err != nil {
			t.Fatal(err)
		}
	}
	return containerIDs
}

func insertMinuteRows(t *testing.T, store *Store, containerID int64, minuteSecond int64, routeKind string, namespaceContainerID any) {
	t.Helper()
	execute(t, store, "INSERT INTO traffic_minute (container_id, minute, received_bytes, transmitted_bytes) VALUES (?, ?, 100, 10)", containerID, minuteSecond)
	execute(t, store, "INSERT INTO connections_minute VALUES (?, ?, 'tcp', '198.51.100.7', 443, 1, 1000)", containerID, minuteSecond)
	execute(t, store, "INSERT INTO route_snapshots (container_id, observed_at, kind, namespace_container_id) VALUES (?, ?, ?, ?)", containerID, minuteSecond, routeKind, namespaceContainerID)
}

func execute(t *testing.T, store *Store, statement string, arguments ...any) {
	t.Helper()
	if _, err := store.database.Exec(statement, arguments...); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}

func recentRowKeys(containerID int64, seconds []int64) []string {
	var keys []string
	for _, second := range seconds {
		keys = append(keys, fmt.Sprintf("%d@%d", containerID, second))
	}
	return keys
}

func queryStrings(t *testing.T, store *Store, query string) []string {
	t.Helper()
	rows, err := store.database.Query(query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	var values []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			t.Fatal(err)
		}
		values = append(values, value)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return values
}

func queryPlan(t *testing.T, store *Store, query string) []string {
	t.Helper()
	placeholderValues := make([]any, strings.Count(query, "?"))
	rows, err := store.database.Query("EXPLAIN QUERY PLAN "+query, placeholderValues...)
	if err != nil {
		t.Fatalf("explain %s: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	var planSteps []string
	for rows.Next() {
		var stepID, parentID, unused int
		var detail string
		if err := rows.Scan(&stepID, &parentID, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		planSteps = append(planSteps, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return planSteps
}

func pragmaValue(t *testing.T, store *Store, pragma string) int64 {
	t.Helper()
	var value int64
	if err := store.database.QueryRow("PRAGMA " + pragma).Scan(&value); err != nil {
		t.Fatal(err)
	}
	return value
}
