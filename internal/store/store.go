// Package store keeps the outcome of every read of every provider in a local
// SQLite database. Saving the same read twice changes nothing, so no total
// depends on how often a source is read.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// How long to wait for another process that is writing.
const busyTimeout = 5 * time.Second

// Each migration is applied once, in this order: the database counts how many
// it has in user_version. A released one is never changed.
//
// Amounts are millionths of a currency unit and times are Unix milliseconds.
var migrations = []string{`
CREATE TABLE reads (
	provider TEXT    NOT NULL,
	source   TEXT    NOT NULL,
	label    TEXT    NOT NULL,
	tried_at INTEGER NOT NULL,
	ok_at    INTEGER,
	problem  TEXT    NOT NULL,
	PRIMARY KEY (provider, source, label)
) STRICT;

CREATE TABLE subscriptions (
	provider    TEXT    NOT NULL PRIMARY KEY,
	state       TEXT    NOT NULL,
	plan        TEXT    NOT NULL,
	observed_at INTEGER NOT NULL
) STRICT;

CREATE TABLE quota_samples (
	provider     TEXT    NOT NULL,
	quota_window TEXT    NOT NULL,
	observed_at  INTEGER NOT NULL,
	source       TEXT    NOT NULL,
	used_percent REAL    CHECK (used_percent >= 0),
	resets_at    INTEGER,
	origin       TEXT    NOT NULL,
	PRIMARY KEY (provider, quota_window, observed_at)
) STRICT;

CREATE TABLE balance_samples (
	provider    TEXT    NOT NULL,
	currency    TEXT    NOT NULL,
	observed_at INTEGER NOT NULL,
	source      TEXT    NOT NULL,
	total       INTEGER NOT NULL,
	granted     INTEGER,
	topped_up   INTEGER,
	origin      TEXT    NOT NULL,
	PRIMARY KEY (provider, currency, observed_at)
) STRICT;

CREATE TABLE keys (
	provider    TEXT    NOT NULL,
	key         TEXT    NOT NULL,
	label       TEXT    NOT NULL,
	observed_at INTEGER NOT NULL, -- of the newest spend read of this key
	PRIMARY KEY (provider, key)
) STRICT;

CREATE TABLE daily_spend (
	provider         TEXT    NOT NULL,
	key              TEXT    NOT NULL,
	day              TEXT    NOT NULL,
	model            TEXT    NOT NULL,
	currency         TEXT    NOT NULL,
	cost             INTEGER NOT NULL,
	refunded         INTEGER NOT NULL,
	requests         INTEGER NOT NULL,
	input_tokens     INTEGER,
	output_tokens    INTEGER,
	reasoning_tokens INTEGER,
	cache_read       INTEGER,
	cache_write      INTEGER,
	origin           TEXT    NOT NULL,
	PRIMARY KEY (provider, key, day, model, currency)
) STRICT;
`, `
-- What each session sent last, to tell new values from repeated ones.
CREATE TABLE sessions (
	provider TEXT    NOT NULL,
	session  TEXT    NOT NULL,
	source   TEXT    NOT NULL, -- '' stands for the session itself
	marker   TEXT    NOT NULL,
	seen_at  INTEGER NOT NULL,
	PRIMARY KEY (provider, session, source)
) STRICT;
`}

// Store is the open database.
type Store struct {
	db *sql.DB
}

// DefaultPath is where the database is kept.
func DefaultPath() (string, error) {
	dir := os.Getenv("XDG_DATA_HOME")
	switch {
	case dir == "":
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".local", "share")
	case !filepath.IsAbs(dir):
		return "", errors.New("path in $XDG_DATA_HOME is relative")
	}
	return filepath.Join(dir, "burntop", "usage.db"), nil
}

// Open opens the database at path, creating it if it is missing and bringing
// its tables up to date. Only the user can read it.
func Open(ctx context.Context, path string) (*Store, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := private(path); err != nil {
		return nil, err
	}

	// As a URI, so that "?", "#" and "%" in the path stay part of the path. A
	// transaction takes the write lock when it begins: taking it later can
	// fail at once instead of waiting. What a query sorts or groups stays in
	// memory: with a month of samples, temporary files take twice as long.
	dsn := url.URL{
		Scheme:   "file",
		Path:     path,
		RawQuery: fmt.Sprintf("_pragma=busy_timeout(%d)&_pragma=temp_store(memory)&_txlock=immediate", busyTimeout.Milliseconds()),
	}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	if err := migrate(ctx, db); err != nil {
		db.Close()
		return nil, fmt.Errorf("open the database: %w", err)
	}
	return &Store{db: db}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// private creates the database file, or takes away the access that others
// have to it. SQLite would create it readable by all, and it gives its WAL and
// shared-memory files the mode of the database.
func private(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	switch {
	case err == nil:
		return f.Close()
	case !errors.Is(err, fs.ErrExist):
		return err
	}
	// An existing database is not opened here: closing any descriptor of a
	// file drops the locks that SQLite holds on it in this process.
	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		info, err := os.Stat(name)
		if errors.Is(err, fs.ErrNotExist) && name != path {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode().Perm()&^0o600 != 0 {
			// Another process can remove the WAL at any time.
			err := os.Chmod(name, 0o600)
			if err != nil && (name == path || !errors.Is(err, fs.ErrNotExist)) {
				return err
			}
		}
	}
	return nil
}

func migrate(ctx context.Context, db *sql.DB) error {
	// Checked before anything is written: a database of a newer burntop must
	// stay as it is.
	version, err := schemaVersion(ctx, db)
	if err != nil {
		return err
	}
	if err := useWAL(ctx, db); err != nil {
		return err
	}
	for version < len(migrations) {
		if version, err = migrateOne(ctx, db); err != nil {
			return err
		}
	}
	return nil
}

// migrateOne applies the next migration, if there still is one, and returns
// the version of the database.
func migrateOne(ctx context.Context, db *sql.DB) (int, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	// Read again under the write lock: another process may have migrated.
	version, err := schemaVersion(ctx, tx)
	if err != nil || version == len(migrations) {
		return version, err
	}
	if _, err := tx.ExecContext(ctx, migrations[version]); err != nil {
		return 0, err
	}
	version++
	// A pragma does not take parameters.
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", version)); err != nil {
		return 0, err
	}
	return version, tx.Commit()
}

func schemaVersion(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (int, error) {
	var version int
	if err := q.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return 0, err
	}
	if version > len(migrations) {
		return 0, fmt.Errorf("it has version %d and this burntop knows up to %d: update burntop", version, len(migrations))
	}
	return version, nil
}

// useWAL lets the dashboard read while another process writes. The mode is
// kept in the file. When two processes change it at the same moment, SQLite
// reports one as busy without waiting, so that one tries again.
func useWAL(ctx context.Context, db *sql.DB) error {
	deadline := time.Now().Add(busyTimeout)
	for {
		_, err := db.ExecContext(ctx, "PRAGMA journal_mode = WAL")
		var sqliteErr *sqlite.Error
		if !errors.As(err, &sqliteErr) || sqliteErr.Code()&0xff != sqlite3.SQLITE_BUSY || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}
