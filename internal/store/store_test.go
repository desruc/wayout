package store

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestOpenMigratesEmptyDatabase(t *testing.T) {
	dataDir := t.TempDir()
	store := openStore(t, dataDir)

	if version := schemaVersion(t, store); version != len(migrations) {
		t.Errorf("schema version = %d, want %d", version, len(migrations))
	}

	wantTables := []string{"connections_minute", "containers", "exit_ip_checks", "route_snapshots", "traffic_minute"}
	if tables := tableNames(t, store); !slices.Equal(tables, wantTables) {
		t.Errorf("tables = %v, want %v", tables, wantTables)
	}

	var autoVacuumMode int
	if err := store.database.QueryRow("PRAGMA auto_vacuum").Scan(&autoVacuumMode); err != nil {
		t.Fatal(err)
	}
	if autoVacuumMode != 2 {
		t.Errorf("auto_vacuum = %d, want 2 (incremental)", autoVacuumMode)
	}

	databaseInfo, err := os.Stat(filepath.Join(dataDir, "wayout.db"))
	if err != nil {
		t.Fatal(err)
	}
	if mode := databaseInfo.Mode().Perm(); mode != 0o600 {
		t.Errorf("database mode = %v, want -rw-------", mode)
	}
}

func TestOpenAgainKeepsSchemaAndData(t *testing.T) {
	dataDir := t.TempDir()
	firstStore := openStore(t, dataDir)
	if _, err := firstStore.database.Exec("INSERT INTO containers (name) VALUES ('sonarr')"); err != nil {
		t.Fatal(err)
	}
	firstSchema := schemaDefinitions(t, firstStore)
	if err := firstStore.Close(); err != nil {
		t.Fatal(err)
	}

	secondStore := openStore(t, dataDir)

	if version := schemaVersion(t, secondStore); version != len(migrations) {
		t.Errorf("schema version = %d, want %d", version, len(migrations))
	}
	if secondSchema := schemaDefinitions(t, secondStore); secondSchema != firstSchema {
		t.Errorf("schema changed on reopening:\n%s\nwant\n%s", secondSchema, firstSchema)
	}
	var containerName string
	if err := secondStore.database.QueryRow("SELECT name FROM containers").Scan(&containerName); err != nil {
		t.Fatal(err)
	}
	if containerName != "sonarr" {
		t.Errorf("container name = %q, want sonarr", containerName)
	}
}

func TestMigrateFailureKeepsPreviousVersion(t *testing.T) {
	store := openStore(t, t.TempDir())
	failingMigrations := append(slices.Clone(migrations),
		"CREATE TABLE added_by_failed_migration (id INTEGER); CREATE TABLE broken (",
	)

	err := migrate(t.Context(), store.database, failingMigrations)

	wantError := fmt.Sprintf("migrate to schema version %d:", len(migrations)+1)
	if err == nil || !strings.Contains(err.Error(), wantError) {
		t.Fatalf("migrate error = %v, want it to contain %q", err, wantError)
	}
	if version := schemaVersion(t, store); version != len(migrations) {
		t.Errorf("schema version = %d, want %d", version, len(migrations))
	}
	if tables := tableNames(t, store); slices.Contains(tables, "added_by_failed_migration") {
		t.Errorf("tables = %v, want the failed migration's table rolled back", tables)
	}
}

func TestOpenRefusesNewerSchema(t *testing.T) {
	dataDir := t.TempDir()
	store := openStore(t, dataDir)
	if _, err := store.database.Exec("PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	_, err := Open(t.Context(), dataDir)

	wantError := "schema version 99 is newer than this version of Wayout supports"
	if err == nil || !strings.Contains(err.Error(), wantError) {
		t.Errorf("Open error = %v, want it to contain %q", err, wantError)
	}
}

func TestEveryConnectionIsConfigured(t *testing.T) {
	store := openStore(t, t.TempDir())
	ctx := t.Context()

	for connectionIndex := range 2 {
		connection, err := store.database.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for pragma, wantValue := range map[string]string{
			"temp_store":   "2",
			"foreign_keys": "1",
			"journal_mode": "wal",
		} {
			var value string
			if err := connection.QueryRowContext(ctx, "PRAGMA "+pragma).Scan(&value); err != nil {
				t.Fatal(err)
			}
			if value != wantValue {
				t.Errorf("connection %d: PRAGMA %s = %s, want %s", connectionIndex, pragma, value, wantValue)
			}
		}
		if err := connection.Raw(func(any) error { return driver.ErrBadConn }); !errors.Is(err, driver.ErrBadConn) {
			t.Fatalf("discard connection %d: %v", connectionIndex, err)
		}
	}
}

func TestStoreUsesOneConnection(t *testing.T) {
	store := openStore(t, t.TempDir())

	if maxOpenConnections := store.database.Stats().MaxOpenConnections; maxOpenConnections != 1 {
		t.Errorf("MaxOpenConnections = %d, want 1", maxOpenConnections)
	}
}

func TestSizeCountsDatabaseAndWriteAheadLog(t *testing.T) {
	dataDir := t.TempDir()
	store := openStore(t, dataDir)
	if _, err := store.database.Exec("INSERT INTO containers (name) VALUES ('sonarr')"); err != nil {
		t.Fatal(err)
	}

	size, err := store.Size()
	if err != nil {
		t.Fatalf("Size: %v", err)
	}

	databaseInfo, err := os.Stat(filepath.Join(dataDir, "wayout.db"))
	if err != nil {
		t.Fatal(err)
	}
	writeAheadLogInfo, err := os.Stat(filepath.Join(dataDir, "wayout.db-wal"))
	if err != nil {
		t.Fatal(err)
	}
	if writeAheadLogInfo.Size() == 0 {
		t.Fatal("wayout.db-wal is empty, want the insert in it")
	}
	if wantSize := databaseInfo.Size() + writeAheadLogInfo.Size(); size != wantSize {
		t.Errorf("Size = %d, want %d (wayout.db %d + wayout.db-wal %d)", size, wantSize, databaseInfo.Size(), writeAheadLogInfo.Size())
	}
}

func openStore(t *testing.T, dataDir string) *Store {
	t.Helper()
	store, err := Open(t.Context(), dataDir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func schemaVersion(t *testing.T, store *Store) int {
	t.Helper()
	var version int
	if err := store.database.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	return version
}

func tableNames(t *testing.T, store *Store) []string {
	t.Helper()
	rows, err := store.database.Query("SELECT name FROM sqlite_schema WHERE type = 'table' ORDER BY name")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return names
}

func schemaDefinitions(t *testing.T, store *Store) string {
	t.Helper()
	var definitions string
	if err := store.database.QueryRow("SELECT group_concat(sql, ';') FROM (SELECT sql FROM sqlite_schema ORDER BY name)").Scan(&definitions); err != nil {
		t.Fatal(err)
	}
	return definitions
}
