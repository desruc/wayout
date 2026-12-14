package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

func migrate(ctx context.Context, database *sql.DB, migrations []string) error {
	for {
		applied, err := applyNextMigration(ctx, database, migrations)
		if err != nil || !applied {
			return err
		}
	}
}

func applyNextMigration(ctx context.Context, database *sql.DB, migrations []string) (applied bool, err error) {
	transaction, err := database.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() {
		if rollbackErr := transaction.Rollback(); !errors.Is(rollbackErr, sql.ErrTxDone) {
			err = errors.Join(err, rollbackErr)
		}
	}()

	var currentVersion int
	if err := transaction.QueryRowContext(ctx, "PRAGMA user_version").Scan(&currentVersion); err != nil {
		return false, fmt.Errorf("read schema version: %w", err)
	}

	latestVersion := len(migrations)
	if currentVersion > latestVersion {
		return false, fmt.Errorf("schema version %d is newer than this version of Wayout supports (%d); run a newer Wayout", currentVersion, latestVersion)
	}
	if currentVersion == latestVersion {
		return false, transaction.Commit()
	}

	nextVersion := currentVersion + 1
	if _, err := transaction.ExecContext(ctx, migrations[nextVersion-1]); err != nil {
		return false, fmt.Errorf("migrate to schema version %d: %w", nextVersion, err)
	}
	if _, err := transaction.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", nextVersion)); err != nil {
		return false, fmt.Errorf("record schema version %d: %w", nextVersion, err)
	}
	if err := transaction.Commit(); err != nil {
		return false, fmt.Errorf("commit schema version %d: %w", nextVersion, err)
	}
	return true, nil
}
