// Package storage berisi database SQLite yang dipakai bersama oleh sesi
// whatsmeow (tabel whatsmeow_*) dan data klien wa-notif (tabel wn_*).
package storage

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// Open membuka (dan membuat bila belum ada) file SQLite di dbPath.
func Open(dbPath string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0755); err != nil {
		return nil, fmt.Errorf("failed to create storage directory for %s: %w", dbPath, err)
	}
	dsn := fmt.Sprintf("file:%s?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to open sqlite database: %w", err)
	}
	return db, nil
}

// migrations: tiap elemen adalah satu versi skema wn_*. Jangan ubah elemen
// yang sudah dirilis; tambahkan elemen baru di akhir.
var migrations = []string{
	// v1: klien dan token API
	`CREATE TABLE wn_clients (
		id                TEXT PRIMARY KEY,
		name              TEXT NOT NULL,
		jid               TEXT UNIQUE,
		default_recipient TEXT NOT NULL DEFAULT '',
		created_at        INTEGER NOT NULL,
		deleted_at        INTEGER
	);
	CREATE TABLE wn_tokens (
		id           INTEGER PRIMARY KEY AUTOINCREMENT,
		client_id    TEXT NOT NULL REFERENCES wn_clients(id),
		token_hash   BLOB NOT NULL UNIQUE,
		prefix       TEXT NOT NULL,
		created_at   INTEGER NOT NULL,
		expires_at   INTEGER,
		revoked_at   INTEGER,
		last_used_at INTEGER
	);
	CREATE INDEX wn_tokens_client ON wn_tokens(client_id);`,
	// v2: pengingat kedaluwarsa token; nomor tujuan pendaftaran klien
	`ALTER TABLE wn_tokens ADD COLUMN reminded_at INTEGER;
	ALTER TABLE wn_clients ADD COLUMN phone TEXT NOT NULL DEFAULT '';`,
}

// Migrate menerapkan migrasi wn_* yang belum diterapkan.
func Migrate(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS wn_version (version INTEGER NOT NULL)`); err != nil {
		return fmt.Errorf("create wn_version: %w", err)
	}

	var current int
	err := db.QueryRowContext(ctx, `SELECT version FROM wn_version`).Scan(&current)
	switch {
	case err == sql.ErrNoRows:
		if _, err := db.ExecContext(ctx, `INSERT INTO wn_version (version) VALUES (0)`); err != nil {
			return fmt.Errorf("init wn_version: %w", err)
		}
	case err != nil:
		return fmt.Errorf("read wn_version: %w", err)
	}

	for v := current; v < len(migrations); v++ {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, migrations[v]); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("apply wn migration v%d: %w", v+1, err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE wn_version SET version = ?`, v+1); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("bump wn_version to %d: %w", v+1, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit wn migration v%d: %w", v+1, err)
		}
	}
	return nil
}

// Waktu disimpan sebagai INTEGER milidetik Unix.

func toMillis(t time.Time) int64 { return t.UnixMilli() }

func toMillisPtr(t *time.Time) sql.NullInt64 {
	if t == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: t.UnixMilli(), Valid: true}
}

func fromMillis(ms int64) time.Time { return time.UnixMilli(ms) }

func fromMillisPtr(n sql.NullInt64) *time.Time {
	if !n.Valid {
		return nil
	}
	t := time.UnixMilli(n.Int64)
	return &t
}
