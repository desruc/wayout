package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const (
	deletionWindowSeconds = int64(time.Hour / time.Second)
	vacuumPagesPerStep    = 1024
)

var perContainerDeletions = []string{
	"DELETE FROM connections_minute WHERE container_id IN (SELECT id FROM containers) AND minute < ?",
	"DELETE FROM traffic_minute WHERE container_id IN (SELECT id FROM containers) AND minute < ?",
	"DELETE FROM route_snapshots WHERE container_id IN (SELECT id FROM containers) AND observed_at < ?",
}

const exitIPCheckDeletion = "DELETE FROM exit_ip_checks WHERE checked_at < ?"

const oldestRecordedSecondQuery = `
SELECT min(oldest) FROM (
	SELECT (SELECT min(minute) FROM connections_minute WHERE container_id = containers.id) AS oldest FROM containers
	UNION ALL
	SELECT (SELECT min(minute) FROM traffic_minute WHERE container_id = containers.id) FROM containers
	UNION ALL
	SELECT (SELECT min(observed_at) FROM route_snapshots WHERE container_id = containers.id) FROM containers
	UNION ALL
	SELECT min(checked_at) FROM exit_ip_checks
)`

const expiredDaysDeletion = "DELETE FROM connections_day WHERE container_id IN (SELECT id FROM containers) AND day < ?"

const dayTotalsRebuild = dayTotalsFromMinutes + `
WHERE connection.container_id IN (SELECT id FROM containers) AND connection.minute >= ? AND connection.minute < ?` + dayTotalsUpsert

const unreferencedContainersDeletion = `
DELETE FROM containers
WHERE NOT EXISTS (SELECT 1 FROM connections_minute WHERE container_id = containers.id)
	AND NOT EXISTS (SELECT 1 FROM connections_day WHERE container_id = containers.id)
	AND NOT EXISTS (SELECT 1 FROM traffic_minute WHERE container_id = containers.id)
	AND NOT EXISTS (SELECT 1 FROM route_snapshots WHERE container_id = containers.id)
	AND id NOT IN (SELECT namespace_container_id FROM route_snapshots WHERE namespace_container_id IS NOT NULL)
	AND id NOT IN (SELECT proxy_container_id FROM route_snapshots WHERE proxy_container_id IS NOT NULL)
	AND id NOT IN (SELECT vpn_container_id FROM exit_ip_checks WHERE vpn_container_id IS NOT NULL)`

func (store *Store) DeleteBefore(ctx context.Context, cutoff time.Time) error {
	cutoffSecond := cutoff.Unix()

	for {
		var oldestSecond sql.NullInt64
		if err := store.database.QueryRowContext(ctx, oldestRecordedSecondQuery).Scan(&oldestSecond); err != nil {
			return fmt.Errorf("find the oldest recorded time: %w", err)
		}
		if !oldestSecond.Valid || oldestSecond.Int64 >= cutoffSecond {
			break
		}
		windowEndSecond := min(oldestSecond.Int64+deletionWindowSeconds, cutoffSecond)
		if err := store.deleteRowsBefore(ctx, windowEndSecond); err != nil {
			return fmt.Errorf("delete rows before %s: %w", time.Unix(windowEndSecond, 0).UTC().Format(time.RFC3339), err)
		}
	}

	if err := store.deleteExpiredDays(ctx, cutoffSecond); err != nil {
		return fmt.Errorf("delete the days before %s: %w", cutoff.UTC().Format(time.RFC3339), err)
	}

	if _, err := store.database.ExecContext(ctx, unreferencedContainersDeletion); err != nil {
		return fmt.Errorf("delete unreferenced containers: %w", err)
	}

	var freePages int64
	if err := store.database.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&freePages); err != nil {
		return fmt.Errorf("count free pages: %w", err)
	}
	for range (freePages + vacuumPagesPerStep - 1) / vacuumPagesPerStep {
		if _, err := store.database.ExecContext(ctx, fmt.Sprintf("PRAGMA incremental_vacuum(%d)", vacuumPagesPerStep)); err != nil {
			return fmt.Errorf("release free pages: %w", err)
		}
	}
	return nil
}

func (store *Store) deleteRowsBefore(ctx context.Context, windowEndSecond int64) (err error) {
	transaction, err := store.database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if rollbackErr := transaction.Rollback(); !errors.Is(rollbackErr, sql.ErrTxDone) {
			err = errors.Join(err, rollbackErr)
		}
	}()

	for _, statement := range perContainerDeletions {
		if _, err := transaction.ExecContext(ctx, statement, windowEndSecond); err != nil {
			return err
		}
	}
	if _, err := transaction.ExecContext(ctx, exitIPCheckDeletion, windowEndSecond); err != nil {
		return err
	}
	return transaction.Commit()
}

func (store *Store) deleteExpiredDays(ctx context.Context, cutoffSecond int64) (err error) {
	transaction, err := store.database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if rollbackErr := transaction.Rollback(); !errors.Is(rollbackErr, sql.ErrTxDone) {
			err = errors.Join(err, rollbackErr)
		}
	}()

	if _, err := transaction.ExecContext(ctx, expiredDaysDeletion, cutoffSecond); err != nil {
		return err
	}
	if cutoffSecond%secondsPerDay != 0 {
		if _, err := transaction.ExecContext(ctx, dayTotalsRebuild, cutoffSecond, cutoffSecond-cutoffSecond%secondsPerDay+secondsPerDay); err != nil {
			return err
		}
	}
	return transaction.Commit()
}
