package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

const (
	databaseFileName    = "wayout.db"
	readOnlyConnections = 4
)

type Store struct {
	database     *sql.DB
	databasePath string
}

func Open(ctx context.Context, dataDir string, logger *slog.Logger) (*Store, error) {
	databasePath := filepath.Join(dataDir, databaseFileName)

	databaseFile, err := os.OpenFile(databasePath, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create database: %w", err)
	}
	if err := databaseFile.Close(); err != nil {
		return nil, fmt.Errorf("create database: %w", err)
	}

	database, err := sql.Open("sqlite", databasePath+"?"+connectionParameters().Encode())
	if err != nil {
		return nil, fmt.Errorf("open database %s: %w", databasePath, err)
	}
	// SQLite's busy handler polls, so a writer waiting on another connection
	// can lose the lock to a loop of short transactions until its busy timeout
	// expires. With one connection, database/sql queues callers instead.
	database.SetMaxOpenConns(1)

	if err := migrate(ctx, database, migrations, logger); err != nil {
		return nil, errors.Join(fmt.Errorf("migrate database %s: %w", databasePath, err), database.Close())
	}
	return &Store{database: database, databasePath: databasePath}, nil
}

func OpenReadOnly(ctx context.Context, dataDir string) (*Store, error) {
	databasePath, err := filepath.Abs(filepath.Join(dataDir, databaseFileName))
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	parameters := url.Values{
		"mode":          {"ro"},
		"_busy_timeout": {"5000"},
		"_pragma":       {"temp_store(MEMORY)"},
	}
	databaseURI := url.URL{Scheme: "file", Path: databasePath, RawQuery: parameters.Encode()}
	database, err := sql.Open("sqlite", databaseURI.String())
	if err != nil {
		return nil, fmt.Errorf("open database %s: %w", databasePath, err)
	}
	database.SetMaxOpenConns(readOnlyConnections)

	var schemaVersion int
	if err := database.QueryRowContext(ctx, "PRAGMA user_version").Scan(&schemaVersion); err != nil {
		return nil, errors.Join(fmt.Errorf("open database %s read-only, which wayout run creates: %w", databasePath, err), database.Close())
	}
	if schemaVersion != len(migrations) {
		return nil, errors.Join(fmt.Errorf("database %s has schema version %d, but this version of Wayout reads version %d; run the same version as wayout run", databasePath, schemaVersion, len(migrations)), database.Close())
	}
	return &Store{database: database, databasePath: databasePath}, nil
}

func (store *Store) Close() error {
	return store.database.Close()
}

func (store *Store) Size() (int64, error) {
	databaseInfo, err := os.Stat(store.databasePath)
	if err != nil {
		return 0, fmt.Errorf("measure database: %w", err)
	}
	writeAheadLogInfo, err := os.Stat(store.databasePath + "-wal")
	if errors.Is(err, fs.ErrNotExist) {
		return databaseInfo.Size(), nil
	}
	if err != nil {
		return 0, fmt.Errorf("measure write-ahead log: %w", err)
	}
	return databaseInfo.Size() + writeAheadLogInfo.Size(), nil
}

func connectionParameters() url.Values {
	return url.Values{
		"_auto_vacuum":  {"INCREMENTAL"},
		"_journal_mode": {"WAL"},
		"_foreign_keys": {"1"},
		"_busy_timeout": {"5000"},
		"_txlock":       {"immediate"},
		// SQLite otherwise writes sorts, temporary tables and statement
		// journals to the system temp folder, which is read-only in the image.
		"_pragma": {"temp_store(MEMORY)"},
	}
}
