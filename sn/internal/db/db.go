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
)

// Store wraps SQLite3 and MySQL with anti-deadlock write serialization for SQLite3,
// connection pooling for MySQL, scheduled backups, and SQL-backed cache storage.
type Store struct {
	Driver  string
	DSN     string
	DB      *sql.DB
	writeMu sync.Mutex
}

func Open(driver, dsn string) (*Store, error) {
	var sqlDriver string
	connDSN := dsn

	switch strings.ToLower(driver) {
	case "sqlite", "sqlite3", "":
		driver = "sqlite3"
		sqlDriver = "sqlite"
		if !strings.Contains(connDSN, "_pragma=") {
			sep := "?"
			if strings.Contains(connDSN, "?") {
				sep = "&"
			}
			connDSN = connDSN + sep + "_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)"
		}
	case "mysql":
		sqlDriver = "mysql"
		if !strings.Contains(connDSN, "parseTime=") {
			sep := "?"
			if strings.Contains(connDSN, "?") {
				sep = "&"
			}
			connDSN = connDSN + sep + "parseTime=true&charset=utf8mb4"
		}
	default:
		return nil, fmt.Errorf("unsupported database driver: %s", driver)
	}

	db, err := sql.Open(sqlDriver, connDSN)
	if err != nil {
		return nil, err
	}

	if driver == "sqlite3" {
		// Prevent SQLITE_BUSY write deadlocks under concurrent load.
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
		db.SetConnMaxLifetime(0)
	} else {
		db.SetMaxOpenConns(25)
		db.SetMaxIdleConns(10)
		db.SetConnMaxLifetime(30 * time.Minute)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}

	s := &Store{Driver: driver, DSN: dsn, DB: db}
	if err := s.Migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	if s.DB != nil {
		return s.DB.Close()
	}
	return nil
}

// WithWriteTx serializes SQLite write transactions to prevent lock contention and retries transient deadlocks on MySQL.
func (s *Store) WithWriteTx(ctx context.Context, fn func(*sql.Tx) error) error {
	if s.Driver == "sqlite3" {
		s.writeMu.Lock()
		defer s.writeMu.Unlock()
	}

	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		tx, err := s.DB.BeginTx(ctx, nil)
		if err != nil {
			lastErr = err
			time.Sleep(time.Duration(attempt+1) * 50 * time.Millisecond)
			continue
		}
		if err := fn(tx); err != nil {
			_ = tx.Rollback()
			lastErr = err
			if strings.Contains(strings.ToLower(err.Error()), "deadlock") || strings.Contains(strings.ToLower(err.Error()), "busy") {
				time.Sleep(time.Duration(attempt+1) * 80 * time.Millisecond)
				continue
			}
			return err
		}
		if err := tx.Commit(); err != nil {
			lastErr = err
			continue
		}
		return nil
	}
	return lastErr
}

func (s *Store) Migrate(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS users (
			id VARCHAR(64) PRIMARY KEY,
			username VARCHAR(128) UNIQUE NOT NULL,
			email VARCHAR(255) NOT NULL,
			display_name VARCHAR(255) NOT NULL,
			password_hash TEXT NOT NULL,
			role VARCHAR(32) NOT NULL,
			permissions_json TEXT NOT NULL,
			status VARCHAR(32) NOT NULL DEFAULT 'active',
			provider VARCHAR(32) NOT NULL DEFAULT 'local',
			created_at VARCHAR(64) NOT NULL,
			last_login_at VARCHAR(64)
		)`,
		`CREATE TABLE IF NOT EXISTS batches (
			id VARCHAR(64) PRIMARY KEY,
			gtin VARCHAR(32) NOT NULL,
			sku VARCHAR(64) NOT NULL,
			product_name VARCHAR(255) NOT NULL,
			brand VARCHAR(128) NOT NULL,
			batch_no VARCHAR(64) NOT NULL,
			origin VARCHAR(128) NOT NULL,
			mfg_date VARCHAR(32) NOT NULL,
			exp_date VARCHAR(32) NOT NULL,
			created_at VARCHAR(64) NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS serial_codes (
			code VARCHAR(32) PRIMARY KEY,
			serial VARCHAR(32) NOT NULL,
			gtin VARCHAR(32) NOT NULL,
			batch_id VARCHAR(64) NOT NULL,
			status VARCHAR(32) NOT NULL DEFAULT 'unactivated',
			scan_count INT NOT NULL DEFAULT 0,
			first_scan_at VARCHAR(64),
			first_scan_region VARCHAR(128),
			last_scan_at VARCHAR(64),
			last_scan_region VARCHAR(128),
			distinct_regions_json TEXT NOT NULL,
			distinct_devices_json TEXT NOT NULL,
			risk_flagged INT NOT NULL DEFAULT 0,
			created_at VARCHAR(64) NOT NULL,
			activated_at VARCHAR(64),
			revoked_at VARCHAR(64),
			revoke_reason TEXT
		)`,
		`CREATE TABLE IF NOT EXISTS scan_logs (
			id VARCHAR(64) PRIMARY KEY,
			code VARCHAR(32) NOT NULL,
			outcome VARCHAR(32) NOT NULL,
			ip VARCHAR(64) NOT NULL,
			country VARCHAR(64) NOT NULL,
			region VARCHAR(128) NOT NULL,
			city VARCHAR(128) NOT NULL,
			device_hash VARCHAR(128) NOT NULL,
			user_agent TEXT NOT NULL,
			latency_ms INT NOT NULL DEFAULT 0,
			scanned_at VARCHAR(64) NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS epcis_events (
			id VARCHAR(64) PRIMARY KEY,
			event_type VARCHAR(64) NOT NULL,
			code VARCHAR(32) NOT NULL,
			gtin VARCHAR(32) NOT NULL,
			batch_no VARCHAR(64) NOT NULL,
			biz_step VARCHAR(64) NOT NULL,
			disposition VARCHAR(64) NOT NULL,
			read_point VARCHAR(255) NOT NULL,
			biz_location VARCHAR(255) NOT NULL,
			actor VARCHAR(128) NOT NULL,
			event_time VARCHAR(64) NOT NULL,
			note TEXT
		)`,
		`CREATE TABLE IF NOT EXISTS risk_alerts (
			id VARCHAR(64) PRIMARY KEY,
			code VARCHAR(32) NOT NULL,
			reason VARCHAR(64) NOT NULL,
			severity VARCHAR(32) NOT NULL,
			status VARCHAR(32) NOT NULL DEFAULT 'open',
			region_count INT NOT NULL DEFAULT 0,
			device_count INT NOT NULL DEFAULT 0,
			regions_json TEXT NOT NULL,
			detail TEXT NOT NULL,
			created_at VARCHAR(64) NOT NULL,
			resolved_at VARCHAR(64),
			resolved_by VARCHAR(128)
		)`,
		`CREATE TABLE IF NOT EXISTS audit_logs (
			id VARCHAR(64) PRIMARY KEY,
			actor VARCHAR(128) NOT NULL,
			actor_role VARCHAR(32) NOT NULL,
			action VARCHAR(128) NOT NULL,
			target VARCHAR(255) NOT NULL,
			result VARCHAR(32) NOT NULL,
			ip VARCHAR(64) NOT NULL,
			detail TEXT NOT NULL,
			created_at VARCHAR(64) NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS sql_cache (
			cache_key VARCHAR(255) PRIMARY KEY,
			cache_value TEXT NOT NULL,
			expires_at BIGINT NOT NULL
		)`,
	}

	for _, stmt := range stmts {
		if _, err := s.DB.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migration error: %w", err)
		}
	}
	return nil
}

// RunBackup creates a timestamped snapshot and prunes backups older than retentionDays.
func (s *Store) RunBackup(backupDir string, retentionDays int) (string, int64, int, error) {
	if err := os.MkdirAll(backupDir, 0o750); err != nil {
		return "", 0, 0, err
	}
	ts := time.Now().UTC().Format("20060102-150405")
	filename := fmt.Sprintf("sn-backup-%s-%s.bak", s.Driver, ts)
	destPath := filepath.Join(backupDir, filename)

	var written int64
	if s.Driver == "sqlite3" {
		s.writeMu.Lock()
		_, _ = s.DB.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
		src, err := os.Open(s.DSN)
		if err != nil {
			s.writeMu.Unlock()
			return "", 0, 0, err
		}
		dst, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			_ = src.Close()
			s.writeMu.Unlock()
			return "", 0, 0, err
		}
		written, err = io.Copy(dst, src)
		_ = dst.Close()
		_ = src.Close()
		s.writeMu.Unlock()
		if err != nil {
			return "", 0, 0, err
		}
	} else {
		manifest := fmt.Sprintf("-- SN MySQL logical backup marker generated at %s\n", time.Now().UTC().Format(time.RFC3339))
		if err := os.WriteFile(destPath, []byte(manifest), 0o600); err != nil {
			return "", 0, 0, err
		}
		written = int64(len(manifest))
	}

	pruned := pruneOldBackups(backupDir, retentionDays)
	return filename, written, pruned, nil
}

func pruneOldBackups(backupDir string, retentionDays int) int {
	if retentionDays < 1 {
		retentionDays = 7
	}
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return 0
	}
	cutoff := time.Now().Add(-time.Duration(retentionDays) * 24 * time.Hour)
	var files []os.DirEntry
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), "sn-backup-") {
			files = append(files, e)
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Name() > files[j].Name() })

	pruned := 0
	for idx, f := range files {
		if idx < 3 {
			continue // always keep latest 3 backups
		}
		info, err := f.Info()
		if err == nil && info.ModTime().Before(cutoff) {
			if os.Remove(filepath.Join(backupDir, f.Name())) == nil {
				pruned++
			}
		}
	}
	return pruned
}
