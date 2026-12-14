package store

import (
	"database/sql"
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

	databaseInfo, err := os.Stat(filepath.Join(dataDir, "wayout.db"))
	if err != nil {
		t.Fatal(err)
	}
	if mode := databaseInfo.Mode().Perm(); mode != 0o600 {
		t.Errorf("database mode = %v, want -rw-------", mode)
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

	var connections []*sql.Conn
	for range 2 {
		connection, err := store.database.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = connection.Close() })
		connections = append(connections, connection)
	}

	for connectionIndex, connection := range connections {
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
