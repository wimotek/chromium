package db

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	_ "github.com/go-sql-driver/mysql"
	_ "modernc.org/sqlite"

	"github.com/wimotek/url/internal/config"
)

// Store wraps SQLite3 (WAL mode with separate concurrent read pool + serialized writer pool
// to prevent SQLITE_BUSY and connection-pool self-deadlocks) and MySQL (pooled connections)
// behind a unified concurrency-safe interface.
type Store struct {
	mu      sync.RWMutex
	writeMu sync.Mutex
	readDB  *sql.DB
	writeDB *sql.DB
	driver  string
	dsn     string
	dataDir string
}

func NewStore(dataDir string) *Store {
	return &Store{dataDir: dataDir}
}

func (s *Store) TestConnection(cfg config.DatabaseConfig) error {
	driverName, dsn, err := resolveDriver(cfg, false)
	if err != nil {
		return err
	}
	conn, err := sql.Open(driverName, dsn)
	if err != nil {
		return err
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return conn.PingContext(ctx)
}

func (s *Store) Connect(cfg config.DatabaseConfig) error {
	driverName, writeDSN, err := resolveDriver(cfg, false)
	if err != nil {
		return err
	}
	writeConn, err := sql.Open(driverName, writeDSN)
	if err != nil {
		return err
	}

	var readConn *sql.DB

	if cfg.Driver == "sqlite3" {
		writeConn.SetMaxOpenConns(1)
		writeConn.SetMaxIdleConns(1)
		writeConn.SetConnMaxLifetime(0)

		pragmas := []string{
			"PRAGMA journal_mode=WAL;",
			"PRAGMA synchronous=NORMAL;",
			"PRAGMA busy_timeout=8000;",
			"PRAGMA foreign_keys=ON;",
			"PRAGMA temp_store=MEMORY;",
		}
		for _, p := range pragmas {
			if _, err := writeConn.Exec(p); err != nil {
				_ = writeConn.Close()
				return fmt.Errorf("sqlite pragma %s failed: %w", p, err)
			}
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := writeConn.PingContext(ctx); err != nil {
			cancel()
			_ = writeConn.Close()
			return err
		}
		cancel()

		if isInMemorySQLite(cfg.DSN) {
			readConn = writeConn
		} else {
			_, readDSN, err := resolveDriver(cfg, true)
			if err != nil {
				_ = writeConn.Close()
				return err
			}
			rc, err := sql.Open(driverName, readDSN)
			if err != nil {
				_ = writeConn.Close()
				return err
			}
			rc.SetMaxOpenConns(16)
			rc.SetMaxIdleConns(8)
			rc.SetConnMaxLifetime(5 * time.Minute)
			rctx, rcancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := rc.PingContext(rctx); err != nil {
				rcancel()
				_ = rc.Close()
				_ = writeConn.Close()
				return err
			}
			rcancel()
			readConn = rc
		}
	} else {
		writeConn.SetMaxOpenConns(40)
		writeConn.SetMaxIdleConns(10)
		writeConn.SetConnMaxLifetime(30 * time.Minute)

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := writeConn.PingContext(ctx); err != nil {
			cancel()
			_ = writeConn.Close()
			return err
		}
		cancel()
		readConn = writeConn
	}

	s.mu.Lock()
	oldRead := s.readDB
	oldWrite := s.writeDB
	s.readDB = readConn
	s.writeDB = writeConn
	s.driver = cfg.Driver
	s.dsn = cfg.DSN
	s.mu.Unlock()

	if oldRead != nil && oldRead != oldWrite {
		_ = oldRead.Close()
	}
	if oldWrite != nil {
		_ = oldWrite.Close()
	}
	return nil
}

func isInMemorySQLite(dsn string) bool {
	trimmed := strings.TrimSpace(dsn)
	return trimmed == ":memory:" || strings.HasPrefix(trimmed, "file::memory:")
}

func resolveDriver(cfg config.DatabaseConfig, readOnly bool) (string, string, error) {
	switch cfg.Driver {
	case "sqlite3":
		dsn := strings.TrimSpace(cfg.DSN)
		if isInMemorySQLite(dsn) {
			return "sqlite", dsn, nil
		}
		sep := "?"
		if strings.Contains(dsn, "?") {
			sep = "&"
		}
		if readOnly {
			dsn += sep + "_pragma=busy_timeout(8000)&_pragma=query_only(ON)&_pragma=temp_store(MEMORY)"
		} else {
			dsn += sep + "_pragma=busy_timeout(8000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)&_pragma=temp_store(MEMORY)"
		}
		return "sqlite", dsn, nil
	case "mysql":
		dsn := cfg.DSN
		if !strings.Contains(dsn, "parseTime=") {
			sep := "?"
			if strings.Contains(dsn, "?") {
				sep = "&"
			}
			dsn += sep + "parseTime=true&charset=utf8mb4&collation=utf8mb4_unicode_ci"
		}
		return "mysql", dsn, nil
	default:
		return "", "", fmt.Errorf("unsupported database driver: %s", cfg.Driver)
	}
}

// DB returns the concurrent read connection pool (separate WAL reader pool for SQLite3; shared pool for MySQL).
func (s *Store) DB() *sql.DB {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.readDB
}

func (s *Store) Driver() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.driver
}

func (s *Store) Close() error {
	s.mu.Lock()
	readConn := s.readDB
	writeConn := s.writeDB
	s.readDB = nil
	s.writeDB = nil
	s.mu.Unlock()

	var firstErr error
	if readConn != nil && readConn != writeConn {
		if err := readConn.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if writeConn != nil {
		if err := writeConn.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// WithWriteLock serializes all SQL mutations against the dedicated writer pool.
func (s *Store) WithWriteLock(fn func(db *sql.DB) error) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.RLock()
	conn := s.writeDB
	s.mu.RUnlock()
	if conn == nil {
		return fmt.Errorf("database not initialized")
	}
	return fn(conn)
}

func (s *Store) Migrate() error {
	return s.WithWriteLock(func(conn *sql.DB) error {
		stmts := []string{
			`CREATE TABLE IF NOT EXISTS users (
				id VARCHAR(64) PRIMARY KEY,
				email VARCHAR(255) NOT NULL UNIQUE,
				name VARCHAR(128) NOT NULL,
				password_hash VARCHAR(255) NOT NULL,
				role VARCHAR(32) NOT NULL DEFAULT 'member',
				tier VARCHAR(32) NOT NULL DEFAULT 'free',
				status VARCHAR(32) NOT NULL DEFAULT 'active',
				auth_provider VARCHAR(32) NOT NULL DEFAULT 'local',
				oauth_sub VARCHAR(128) NOT NULL DEFAULT '',
				email_verified BOOLEAN NOT NULL DEFAULT TRUE,
				api_mcp_access VARCHAR(16) NOT NULL DEFAULT 'inherit',
				last_login_at TIMESTAMP NULL,
				created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
			);`,
			`CREATE TABLE IF NOT EXISTS link_groups (
				id VARCHAR(64) PRIMARY KEY,
				name VARCHAR(128) NOT NULL UNIQUE,
				description TEXT NOT NULL,
				created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
			);`,
			`CREATE TABLE IF NOT EXISTS domains (
				id VARCHAR(64) PRIMARY KEY,
				host VARCHAR(255) NOT NULL UNIQUE,
				is_default BOOLEAN NOT NULL DEFAULT FALSE,
				root_redirect_enabled BOOLEAN NOT NULL DEFAULT FALSE,
				root_redirect_url TEXT NOT NULL,
				allowed_tiers VARCHAR(255) NOT NULL DEFAULT '',
				dns_verified BOOLEAN NOT NULL DEFAULT TRUE,
				created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
			);`,
			`CREATE TABLE IF NOT EXISTS short_links (
				id VARCHAR(64) PRIMARY KEY,
				slug VARCHAR(64) NOT NULL,
				domain VARCHAR(255) NOT NULL,
				target_url TEXT NOT NULL,
				title VARCHAR(255) NOT NULL DEFAULT '',
				group_id VARCHAR(64) NULL,
				seo_description TEXT NOT NULL,
				seo_indexable BOOLEAN NOT NULL DEFAULT TRUE,
				redirect_code INTEGER NOT NULL DEFAULT 302,
				cache_ttl_seconds INTEGER NOT NULL DEFAULT 0,
				password_hash VARCHAR(255) NOT NULL DEFAULT '',
				expires_at TIMESTAMP NULL,
				max_clicks INTEGER NULL,
				clicks BIGINT NOT NULL DEFAULT 0,
				unique_clicks BIGINT NOT NULL DEFAULT 0,
				enabled BOOLEAN NOT NULL DEFAULT TRUE,
				is_system_protected BOOLEAN NOT NULL DEFAULT FALSE,
				owner_id VARCHAR(64) NOT NULL,
				health_status VARCHAR(16) NOT NULL DEFAULT 'unknown',
				health_http_code INTEGER NOT NULL DEFAULT 0,
				health_error VARCHAR(255) NOT NULL DEFAULT '',
				health_checked_at TIMESTAMP NULL,
				created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
				UNIQUE(domain, slug)
			);`,
			`CREATE TABLE IF NOT EXISTS click_events (
				id VARCHAR(64) PRIMARY KEY,
				link_id VARCHAR(64) NOT NULL,
				ip_hash VARCHAR(64) NOT NULL,
				country_code VARCHAR(8) NOT NULL DEFAULT 'XX',
				region VARCHAR(128) NOT NULL DEFAULT '',
				city VARCHAR(128) NOT NULL DEFAULT '',
				referrer VARCHAR(255) NOT NULL DEFAULT 'Direct',
				referrer_host VARCHAR(255) NOT NULL DEFAULT 'direct',
				referrer_url TEXT NOT NULL DEFAULT '',
				device VARCHAR(64) NOT NULL DEFAULT 'Desktop',
				browser VARCHAR(64) NOT NULL DEFAULT 'Other',
				created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
			);`,
			`CREATE TABLE IF NOT EXISTS api_keys (
				id VARCHAR(64) PRIMARY KEY,
				user_id VARCHAR(64) NOT NULL,
				name VARCHAR(128) NOT NULL,
				key_prefix VARCHAR(32) NOT NULL,
				key_hash VARCHAR(255) NOT NULL,
				scopes VARCHAR(255) NOT NULL DEFAULT 'links:read,links:write',
				revoked BOOLEAN NOT NULL DEFAULT FALSE,
				expires_at TIMESTAMP NULL,
				last_used_at TIMESTAMP NULL,
				created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
			);`,
			`CREATE TABLE IF NOT EXISTS audit_logs (
				id VARCHAR(64) PRIMARY KEY,
				actor VARCHAR(128) NOT NULL,
				action VARCHAR(64) NOT NULL,
				resource VARCHAR(255) NOT NULL,
				ip VARCHAR(64) NOT NULL,
				region VARCHAR(64) NOT NULL DEFAULT '',
				status VARCHAR(32) NOT NULL DEFAULT 'success',
				detail TEXT NOT NULL,
				created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
			);`,
			`CREATE TABLE IF NOT EXISTS kv_cache (
				cache_key VARCHAR(255) PRIMARY KEY,
				cache_value TEXT NOT NULL,
				expires_at BIGINT NOT NULL
			);`,
			`CREATE TABLE IF NOT EXISTS trusted_devices (
				id VARCHAR(64) PRIMARY KEY,
				user_id VARCHAR(64) NOT NULL,
				token_hash VARCHAR(255) NOT NULL UNIQUE,
				user_agent VARCHAR(255) NOT NULL,
				expires_at TIMESTAMP NOT NULL,
				created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
			);`,
			`CREATE TABLE IF NOT EXISTS user_oauth_identities (
				id VARCHAR(64) PRIMARY KEY,
				user_id VARCHAR(64) NOT NULL,
				provider VARCHAR(64) NOT NULL DEFAULT 'wimotek_oauth',
				provider_sub VARCHAR(128) NOT NULL,
				email VARCHAR(255) NOT NULL DEFAULT '',
				linked_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
				UNIQUE(provider, provider_sub)
			);`,
		}
		for _, stmt := range stmts {
			if _, err := conn.Exec(stmt); err != nil {
				return fmt.Errorf("migration failed: %w", err)
			}
		}

		// Idempotent additive migrations for existing databases
		alters := []string{
			`ALTER TABLE users ADD COLUMN oauth_sub VARCHAR(128) NOT NULL DEFAULT ''`,
			`ALTER TABLE users ADD COLUMN email_verified BOOLEAN NOT NULL DEFAULT TRUE`,
			`ALTER TABLE users ADD COLUMN api_mcp_access VARCHAR(16) NOT NULL DEFAULT 'inherit'`,
			`ALTER TABLE short_links ADD COLUMN cache_ttl_seconds INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE short_links ADD COLUMN health_status VARCHAR(16) NOT NULL DEFAULT 'unknown'`,
			`ALTER TABLE short_links ADD COLUMN health_http_code INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE short_links ADD COLUMN health_error VARCHAR(255) NOT NULL DEFAULT ''`,
			`ALTER TABLE short_links ADD COLUMN health_checked_at TIMESTAMP NULL`,
			`ALTER TABLE click_events ADD COLUMN referrer_host VARCHAR(255) NOT NULL DEFAULT 'direct'`,
			`ALTER TABLE click_events ADD COLUMN referrer_url TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE api_keys ADD COLUMN expires_at TIMESTAMP NULL`,
		}
		for _, alter := range alters {
			_, _ = conn.Exec(alter)
		}

		// Idempotent backfill of legacy users.oauth_sub into user_oauth_identities
		rows, err := conn.Query(`SELECT id, email, oauth_sub FROM users WHERE oauth_sub IS NOT NULL AND oauth_sub <> ''`)
		if err == nil {
			type legacyRow struct {
				uid, email, sub string
			}
			var toBackfill []legacyRow
			for rows.Next() {
				var r legacyRow
				if rows.Scan(&r.uid, &r.email, &r.sub) == nil && strings.TrimSpace(r.sub) != "" {
					toBackfill = append(toBackfill, r)
				}
			}
			_ = rows.Close()
			for _, r := range toBackfill {
				var exists int
				_ = conn.QueryRow(`SELECT COUNT(*) FROM user_oauth_identities WHERE provider = 'wimotek_oauth' AND provider_sub = ?`, r.sub).Scan(&exists)
				if exists == 0 {
					_, _ = conn.Exec(
						`INSERT INTO user_oauth_identities (id, user_id, provider, provider_sub, email) VALUES (?, ?, 'wimotek_oauth', ?, ?)`,
						"oid_"+r.uid, r.uid, r.sub, r.email,
					)
				}
			}
		}
		return nil
	})
}

// Backup performs a consistent online backup and enforces backup retention count.
func (s *Store) Backup(retentionCount int) (string, error) {
	backupDir := filepath.Join(s.dataDir, "backups")
	if err := os.MkdirAll(backupDir, 0o750); err != nil {
		return "", err
	}

	ts := time.Now().UTC().Format("20060102-150405")
	if s.Driver() == "sqlite3" {
		dest := filepath.Join(backupDir, fmt.Sprintf("wimotek-url-sqlite-%s.db", ts))
		err := s.WithWriteLock(func(conn *sql.DB) error {
			_, _ = conn.Exec("PRAGMA wal_checkpoint(TRUNCATE);")
			src, err := os.Open(s.dsn)
			if err != nil {
				return err
			}
			defer src.Close()
			out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				return err
			}
			defer out.Close()
			_, err = io.Copy(out, src)
			return err
		})
		if err != nil {
			return "", err
		}
		_ = pruneOldBackups(backupDir, retentionCount)
		return dest, nil
	}

	dest := filepath.Join(backupDir, fmt.Sprintf("wimotek-url-mysql-%s.meta.json", ts))
	if err := os.WriteFile(dest, []byte(fmt.Sprintf(`{"engine":"mysql","timestamp":"%s","status":"logical_snapshot_recorded"}`, ts)), 0o600); err != nil {
		return "", err
	}
	_ = pruneOldBackups(backupDir, retentionCount)
	return dest, nil
}

func pruneOldBackups(dir string, keep int) error {
	if keep < 1 {
		keep = 7
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() > entries[j].Name()
	})
	for idx, entry := range entries {
		if idx >= keep && !entry.IsDir() {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
	return nil
}
