package session

import (
	"context"
	"database/sql"
	"database/sql/driver"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"modernc.org/sqlite"
)

//go:embed schema.sql
var sqliteSchema string

// SQLiteStore owns a single connection. A private memory database must never
// silently start over after the loss of that connection.
type SQLiteStore struct {
	db            *sql.DB
	ephemeral     bool
	dir           string // private immutable objects only
	syncDirectory func(string) error
	objects       sync.Map // ephemeral: tree ID -> *sync.Map of immutable copies
}

func OpenSQLite(ctx context.Context, configDir string, ephemeral bool) (*SQLiteStore, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var dir string
	dsn, create := ":memory:", true
	if !ephemeral {
		path, fresh, err := sqlitePath(configDir)
		if err != nil {
			return nil, err
		}
		// Escape the file name separately from the driver options. Reopening
		// an existing store must never create a replacement database.
		dsn = "file:" + (&url.URL{Path: path}).EscapedPath() + "?mode=rw"
		dir = filepath.Join(configDir, "platform", "v2", "trees")
		create = fresh
	}
	base, err := sqlite.NewConnector(dsn)
	if err != nil {
		return nil, err
	}
	connector := &sqliteConnector{Connector: base, ephemeral: ephemeral, create: create}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("open platform database: %w", err)
	}
	return &SQLiteStore{db: db, ephemeral: ephemeral, dir: dir, syncDirectory: syncDir}, nil
}

func (s *SQLiteStore) Persistent() bool { return !s.ephemeral }
func (s *SQLiteStore) Close() error     { return s.db.Close() }

func sqliteDir(configDir string) (string, error) {
	if !filepath.IsAbs(configDir) {
		return "", fmt.Errorf("%w: expected an absolute config directory", ErrInvalidTreeInput)
	}
	// The Windows endpoint normally uses a volume GUID path containing '?'.
	dir, err := pathsecurity.RealPath(configDir)
	if err != nil {
		return "", err
	}
	for _, name := range []string{"platform", "v2"} {
		dir = filepath.Join(dir, name)
		if err := checkTreeInputDir(dir, false); errors.Is(err, os.ErrNotExist) {
			if err := mkdirTreeInputs(dir); err != nil {
				return "", err
			}
		} else if err != nil {
			return "", fmt.Errorf("invalid platform directory %q: %w", dir, err)
		}
	}
	return dir, nil
}

// LockCore serializes persistent Core generations, independently of the IPC
// listener and SQLite's per-transaction locks. Keep the file across restarts
// so all waiters lock the same object, including after a process crash.
func LockCore(ctx context.Context, configDir string) (func() error, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := sqliteDir(configDir)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "core.db.lock")
	if regular, err := isSingleLinkRegularFile(path); err == nil && !regular {
		return nil, fmt.Errorf("invalid platform database lock %q", path)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	file, err := lockIO(ctx, path, true)
	if err != nil {
		return nil, fmt.Errorf("lock platform database %q: %w", path, err)
	}
	return func() error { return unlockFile(file) }, nil
}

func sqlitePath(configDir string) (string, bool, error) {
	dir, err := sqliteDir(configDir)
	if err != nil {
		return "", false, err
	}
	path := filepath.Join(dir, "core.db")
	if regular, err := isSingleLinkRegularFile(path); err == nil {
		if !regular {
			return "", false, fmt.Errorf("invalid platform database file %q", path)
		}
		return path, false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", false, err
	}
	for _, name := range []string{"trees", "routing"} {
		if err := rejectPlatformLogs(filepath.Join(dir, name)); err != nil {
			return "", false, err
		}
	}
	file, err := openTreeInputFile(path, true)
	if err != nil {
		return "", false, err
	}
	return path, true, file.Close()
}

func rejectPlatformLogs(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		// An interrupted deletion may leave only the manifest, or a staged
		// directory with the actual tree log one level further down.
		if filepath.Base(dir) == "trees" && strings.HasPrefix(entry.Name(), ".delete-") &&
			(entry.IsDir() || strings.HasSuffix(entry.Name(), ".json")) {
			return fmt.Errorf("core.db is missing. Incomplete legacy platform deletion detected; refusing to initialize an empty database. Back up the configuration directory and use a separate STARSCODE_HOME for a fresh database. Found %q", filepath.Join(dir, entry.Name()))
		}
		if !entry.IsDir() {
			continue
		}
		for _, name := range []string{"events.jsonl", "commit.json"} {
			path := filepath.Join(dir, entry.Name(), name)
			if _, err := os.Lstat(path); err == nil {
				return fmt.Errorf("core.db is missing. Legacy platform JSONL is unsupported. Back up the configuration directory and use a separate STARSCODE_HOME for a fresh database. Refusing to initialize over legacy data at %q", path)
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

type sqliteConnector struct {
	driver.Connector
	ephemeral bool
	create    bool // only the initial Ping may bootstrap a new database
}

func (c *sqliteConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.configure(ctx, conn.(sqlite.ExecQuerierContext)); err != nil {
		conn.Close()
		return nil, err
	}
	c.create = false
	return conn, nil
}

func (c *sqliteConnector) configure(ctx context.Context, conn sqlite.ExecQuerierContext) error {
	pragma := func(name string, want driver.Value) error {
		rows, err := conn.QueryContext(ctx, "PRAGMA "+name, nil)
		if err != nil {
			return err
		}
		var value [1]driver.Value
		err = rows.Next(value[:])
		if err = errors.Join(err, rows.Close()); err != nil {
			return err
		}
		if value[0] != want {
			return fmt.Errorf("unexpected SQLite %s = %v, want %v", name, value[0], want)
		}
		return nil
	}
	// Refuse a different schema before changing its persistent journal mode.
	version := int64(1)
	if c.create {
		version = 0
	}
	if err := pragma("user_version", version); err != nil {
		return err
	}
	mode := "wal"
	if c.ephemeral {
		mode = "memory"
	}
	for _, setting := range []struct {
		name, value string
		want        driver.Value
	}{
		{"busy_timeout", "5000", int64(5000)},
		{"journal_mode", mode, mode},
		{"synchronous", "NORMAL", int64(1)},
		{"foreign_keys", "ON", int64(1)},
		{"temp_store", "MEMORY", int64(2)},
	} {
		if _, err := conn.ExecContext(ctx, "PRAGMA "+setting.name+"="+setting.value, nil); err != nil {
			return err
		}
		if err := pragma(setting.name, setting.want); err != nil {
			return err
		}
	}
	if !c.create {
		return nil
	}
	if _, err := conn.ExecContext(ctx, sqliteSchema, nil); err != nil {
		return err
	}
	return pragma("user_version", int64(1))
}

func (s *SQLiteStore) CheckpointTruncate(ctx context.Context) error {
	return s.checkpoint(ctx, "TRUNCATE")
}

// CheckpointFull must succeed after marking a deletion, including on retry,
// before the caller removes any external files.
func (s *SQLiteStore) CheckpointFull(ctx context.Context) error {
	return s.checkpoint(ctx, "FULL")
}

func (s *SQLiteStore) checkpoint(ctx context.Context, mode string) error {
	if s.ephemeral {
		return nil
	}
	var busy, frames, copied int
	if err := s.db.QueryRowContext(ctx, "PRAGMA wal_checkpoint("+mode+")").Scan(&busy, &frames, &copied); err != nil {
		return err
	}
	if busy != 0 || frames < 0 || copied != frames {
		return fmt.Errorf("SQLite %s checkpoint busy (%d of %d frames)", mode, copied, frames)
	}
	return nil
}

// Every timestamp used as a SQLite key must have the same fractional width.
func sqliteTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000000000Z")
}

type sqliteScanner interface {
	Scan(...any) error
}

type sqliteReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func sqlitePage[T any](ctx context.Context, db sqliteReader, scan func(sqliteScanner) (T, error), query string, args ...any) ([]T, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var page []T
	for rows.Next() {
		row, err := scan(rows)
		if err != nil {
			return nil, err
		}
		page = append(page, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return page, nil
}

func sqliteChanged(result sql.Result, err, conflict error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return conflict
	}
	return err
}

// Database returns the store behind a Core event writer.
func (s *SQLiteStore) Database() *SQLiteStore { return s }
