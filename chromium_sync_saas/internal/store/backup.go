package store

import (
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// BackupFile describes a persisted database backup archive on disk.
type BackupFile struct {
	Name      string `json:"name"`
	DBType    string `json:"db_type"`
	SizeBytes int64  `json:"size_bytes"`
	CreatedAt string `json:"created_at"`
	ModUnix   int64  `json:"mod_unix"`
}

// BackupConfig controls periodic automated database backups and retention.
type BackupConfig struct {
	Enabled       bool   `json:"enabled"`
	Dir           string `json:"dir"`
	IntervalHours int    `json:"interval_hours"`
	RetainDays    int    `json:"retain_days"`
	MaxFiles      int    `json:"max_files"`
}

// BackupStatus exposes backup scheduler state and existing archives for the Admin UI.
type BackupStatus struct {
	Enabled       bool         `json:"enabled"`
	Dir           string       `json:"dir"`
	IntervalHours int          `json:"interval_hours"`
	RetainDays    int          `json:"retain_days"`
	MaxFiles      int          `json:"max_files"`
	LastBackupAt  string       `json:"last_backup_at"`
	LastBackupOk  bool         `json:"last_backup_ok"`
	LastError     string       `json:"last_error,omitempty"`
	Running       bool         `json:"running"`
	Count         int          `json:"count"`
	TotalBytes    int64        `json:"total_bytes"`
	Files         []BackupFile `json:"files"`
}

func (s *Store) GetBackupConfig() BackupConfig {
	dir := strings.TrimSpace(s.backupDir)
	if dir == "" {
		dir = "/data/backups"
	}
	enabled := s.GetSettingDefault("db_backup_enabled", "1") == "1"
	intervalHours := int(s.GetSettingInt64("db_backup_interval_hours", 6))
	if intervalHours < 1 {
		intervalHours = 6
	} else if intervalHours > 168 {
		intervalHours = 168
	}
	retainDays := int(s.GetSettingInt64("db_backup_retain_days", 7))
	if retainDays < 1 {
		retainDays = 7
	} else if retainDays > 365 {
		retainDays = 365
	}
	maxFiles := int(s.GetSettingInt64("db_backup_max_files", 28))
	if maxFiles < 1 {
		maxFiles = 28
	} else if maxFiles > 500 {
		maxFiles = 500
	}
	return BackupConfig{
		Enabled:       enabled,
		Dir:           dir,
		IntervalHours: intervalHours,
		RetainDays:    retainDays,
		MaxFiles:      maxFiles,
	}
}

func (s *Store) StartBackupLoop() {
	s.backupStateMu.Lock()
	if s.backupStopCh != nil {
		s.backupStateMu.Unlock()
		return
	}
	stopCh := make(chan struct{})
	s.backupStopCh = stopCh
	s.backupStateMu.Unlock()

	go func() {
		// Check shortly after boot whether an initial backup is overdue.
		initTimer := time.NewTimer(90 * time.Second)
		select {
		case <-stopCh:
			initTimer.Stop()
			return
		case <-initTimer.C:
			s.maybeRunScheduledBackup()
		}

		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				s.maybeRunScheduledBackup()
			}
		}
	}()
}

func (s *Store) StopBackupLoop() {
	s.backupStateMu.Lock()
	if s.backupStopCh != nil {
		close(s.backupStopCh)
		s.backupStopCh = nil
	}
	s.backupStateMu.Unlock()
}

func (s *Store) maybeRunScheduledBackup() {
	cfg := s.GetBackupConfig()
	if !cfg.Enabled {
		return
	}
	files, _ := s.ListBackups()
	if len(files) > 0 {
		age := time.Since(time.Unix(files[0].ModUnix, 0))
		if age < time.Duration(cfg.IntervalHours)*time.Hour {
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if bf, err := s.BackupNow(ctx); err != nil {
		log.Printf("[SaaS DB Backup] Scheduled backup failed: %v", err)
	} else {
		log.Printf("[SaaS DB Backup] Scheduled backup completed: %s (%d bytes)", bf.Name, bf.SizeBytes)
	}
}

func (s *Store) isBackupRunning() bool {
	s.backupStateMu.Lock()
	defer s.backupStateMu.Unlock()
	return s.backupRunning
}

// BackupNow creates an atomic gzip-compressed snapshot of SQLite (VACUUM INTO) or MySQL (pure-Go SQL dump)
// and enforces retention limits afterwards.
func (s *Store) BackupNow(ctx context.Context) (*BackupFile, error) {
	if !s.backupRunMu.TryLock() {
		return nil, errors.New("已有备份任务正在执行中，请稍候")
	}
	defer s.backupRunMu.Unlock()

	s.backupStateMu.Lock()
	s.backupRunning = true
	s.backupStateMu.Unlock()
	defer func() {
		s.backupStateMu.Lock()
		s.backupRunning = false
		s.backupStateMu.Unlock()
	}()

	cfg := s.GetBackupConfig()
	if err := os.MkdirAll(cfg.Dir, 0o755); err != nil {
		s.recordBackupOutcome(false, err.Error(), "")
		return nil, err
	}

	s.mu.RLock()
	db := s.db
	dbType := s.dbType
	s.mu.RUnlock()
	if db == nil {
		err := errors.New("database is not open")
		s.recordBackupOutcome(false, err.Error(), "")
		return nil, err
	}

	ts := time.Now().Format("20060102_150405")
	var finalName string
	var err error
	if dbType == "mysql" {
		finalName = fmt.Sprintf("saas_mysql_%s.sql.gz", ts)
		err = backupMySQLGzip(ctx, db, filepath.Join(cfg.Dir, finalName))
	} else {
		finalName = fmt.Sprintf("saas_sqlite_%s.db.gz", ts)
		err = backupSQLiteGzip(ctx, db, filepath.Join(cfg.Dir, finalName))
	}
	if err != nil {
		s.recordBackupOutcome(false, err.Error(), "")
		return nil, err
	}

	info, err := os.Stat(filepath.Join(cfg.Dir, finalName))
	if err != nil {
		s.recordBackupOutcome(false, err.Error(), "")
		return nil, err
	}

	bf := &BackupFile{
		Name:      finalName,
		DBType:    dbType,
		SizeBytes: info.Size(),
		CreatedAt: info.ModTime().Format("2006-01-02 15:04:05"),
		ModUnix:   info.ModTime().Unix(),
	}
	s.recordBackupOutcome(true, "", bf.CreatedAt)
	_ = s.PruneBackups(cfg)
	return bf, nil
}

func (s *Store) recordBackupOutcome(ok bool, errMsg, at string) {
	s.backupStateMu.Lock()
	s.lastBackupOk = ok
	s.lastBackupErr = errMsg
	if at != "" {
		s.lastBackupAt = at
	}
	s.backupStateMu.Unlock()
	if at != "" {
		_ = s.SetSetting("db_backup_last_at", at)
	}
	if ok {
		_ = s.SetSetting("db_backup_last_err", "")
	} else {
		_ = s.SetSetting("db_backup_last_err", errMsg)
	}
}

func backupSQLiteGzip(ctx context.Context, db *sql.DB, dstGz string) error {
	rawTmp := dstGz + ".raw.tmp"
	gzTmp := dstGz + ".tmp"
	_ = os.Remove(rawTmp)
	_ = os.Remove(gzTmp)
	defer os.Remove(rawTmp)

	escaped := strings.ReplaceAll(rawTmp, "'", "''")
	vacuumCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if _, err := db.ExecContext(vacuumCtx, fmt.Sprintf("VACUUM INTO '%s'", escaped)); err != nil {
		_ = os.Remove(gzTmp)
		return fmt.Errorf("SQLite VACUUM INTO failed: %w", err)
	}

	in, err := os.Open(rawTmp)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(gzTmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(out)
	if _, err := io.Copy(gz, in); err != nil {
		_ = gz.Close()
		_ = out.Close()
		_ = os.Remove(gzTmp)
		return err
	}
	if err := gz.Close(); err != nil {
		_ = out.Close()
		_ = os.Remove(gzTmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(gzTmp)
		return err
	}
	return os.Rename(gzTmp, dstGz)
}

func backupMySQLGzip(ctx context.Context, db *sql.DB, dstGz string) error {
	gzTmp := dstGz + ".tmp"
	_ = os.Remove(gzTmp)

	out, err := os.OpenFile(gzTmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(out)
	fail := func(e error) error {
		_ = gz.Close()
		_ = out.Close()
		_ = os.Remove(gzTmp)
		return e
	}

	header := fmt.Sprintf("-- Chromium Sync SaaS MySQL Backup\n-- Generated at %s\nSET NAMES utf8mb4;\nSET FOREIGN_KEY_CHECKS=0;\n\n", time.Now().Format(time.RFC3339))
	if _, err := gz.Write([]byte(header)); err != nil {
		return fail(err)
	}

	rows, err := db.QueryContext(ctx, "SHOW TABLES")
	if err != nil {
		return fail(err)
	}
	tables := make([]string, 0)
	for rows.Next() {
		var t string
		if rows.Scan(&t) == nil && t != "" {
			tables = append(tables, t)
		}
	}
	_ = rows.Close()

	for _, tbl := range tables {
		var name, createSQL string
		if err := db.QueryRowContext(ctx, "SHOW CREATE TABLE `"+strings.ReplaceAll(tbl, "`", "``")+"`").Scan(&name, &createSQL); err != nil {
			return fail(err)
		}
		if _, err := fmt.Fprintf(gz, "DROP TABLE IF EXISTS `%s`;\n%s;\n\n", tbl, createSQL); err != nil {
			return fail(err)
		}

		dataRows, err := db.QueryContext(ctx, "SELECT * FROM `"+strings.ReplaceAll(tbl, "`", "``")+"`")
		if err != nil {
			return fail(err)
		}
		cols, err := dataRows.Columns()
		if err != nil {
			_ = dataRows.Close()
			return fail(err)
		}
		colList := make([]string, len(cols))
		for i, c := range cols {
			colList[i] = "`" + strings.ReplaceAll(c, "`", "``") + "`"
		}
		prefix := fmt.Sprintf("INSERT INTO `%s` (%s) VALUES (", tbl, strings.Join(colList, ", "))

		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		for dataRows.Next() {
			if err := dataRows.Scan(ptrs...); err != nil {
				_ = dataRows.Close()
				return fail(err)
			}
			formatted := make([]string, len(vals))
			for i, v := range vals {
				formatted[i] = sqlEscapeValue(v)
			}
			if _, err := fmt.Fprintf(gz, "%s%s);\n", prefix, strings.Join(formatted, ", ")); err != nil {
				_ = dataRows.Close()
				return fail(err)
			}
		}
		_ = dataRows.Close()
		if _, err := gz.Write([]byte("\n")); err != nil {
			return fail(err)
		}
	}

	if _, err := gz.Write([]byte("SET FOREIGN_KEY_CHECKS=1;\n")); err != nil {
		return fail(err)
	}
	if err := gz.Close(); err != nil {
		_ = out.Close()
		_ = os.Remove(gzTmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(gzTmp)
		return err
	}
	return os.Rename(gzTmp, dstGz)
}

func sqlEscapeValue(v any) string {
	switch t := v.(type) {
	case nil:
		return "NULL"
	case bool:
		if t {
			return "1"
		}
		return "0"
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return fmt.Sprintf("%v", t)
	case []byte:
		return "'" + escapeMySQLString(string(t)) + "'"
	case string:
		return "'" + escapeMySQLString(t) + "'"
	default:
		return "'" + escapeMySQLString(fmt.Sprintf("%v", t)) + "'"
	}
}

func escapeMySQLString(s string) string {
	r := strings.NewReplacer(
		"\\", "\\\\",
		"'", "\\'",
		"\n", "\\n",
		"\r", "\\r",
		"\x00", "\\0",
		"\x1a", "\\Z",
	)
	return r.Replace(s)
}

// ListBackups enumerates backup archives ordered newest first.
func (s *Store) ListBackups() ([]BackupFile, error) {
	cfg := s.GetBackupConfig()
	entries, err := os.ReadDir(cfg.Dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []BackupFile{}, nil
		}
		return nil, err
	}
	files := make([]BackupFile, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !isAllowedBackupFilename(name) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		dbType := "sqlite"
		if strings.Contains(name, "_mysql_") {
			dbType = "mysql"
		}
		files = append(files, BackupFile{
			Name:      name,
			DBType:    dbType,
			SizeBytes: info.Size(),
			CreatedAt: info.ModTime().Format("2006-01-02 15:04:05"),
			ModUnix:   info.ModTime().Unix(),
		})
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].ModUnix > files[j].ModUnix
	})
	return files, nil
}

// PruneBackups deletes backups exceeding RetainDays or MaxFiles, always retaining at least the newest file.
func (s *Store) PruneBackups(cfg BackupConfig) int {
	files, err := s.ListBackups()
	if err != nil || len(files) <= 1 {
		return 0
	}
	cutoff := time.Now().Add(-time.Duration(cfg.RetainDays) * 24 * time.Hour).Unix()
	removed := 0
	for i, f := range files {
		if i == 0 {
			continue // Always keep the single latest snapshot.
		}
		if (cfg.MaxFiles > 0 && i >= cfg.MaxFiles) || (cfg.RetainDays > 0 && f.ModUnix < cutoff) {
			if os.Remove(filepath.Join(cfg.Dir, f.Name)) == nil {
				removed++
			}
		}
	}
	return removed
}

func isAllowedBackupFilename(name string) bool {
	if name == "" || strings.Contains(name, "/") || strings.Contains(name, "\\") || strings.Contains(name, "..") {
		return false
	}
	if !strings.HasPrefix(name, "saas_") {
		return false
	}
	return strings.HasSuffix(name, ".db.gz") || strings.HasSuffix(name, ".sql.gz") || strings.HasSuffix(name, ".db") || strings.HasSuffix(name, ".sql")
}

// ResolveBackupPath validates a backup filename against path traversal and returns its full path.
func (s *Store) ResolveBackupPath(name string) (string, error) {
	base := filepath.Base(strings.TrimSpace(name))
	if !isAllowedBackupFilename(base) {
		return "", errors.New("无效的备份文件名")
	}
	cfg := s.GetBackupConfig()
	full := filepath.Join(cfg.Dir, base)
	if _, err := os.Stat(full); err != nil {
		return "", errors.New("备份文件不存在")
	}
	return full, nil
}

// DeleteBackup removes a specific backup archive safely.
func (s *Store) DeleteBackup(name string) error {
	full, err := s.ResolveBackupPath(name)
	if err != nil {
		return err
	}
	return os.Remove(full)
}

// BackupStatus returns scheduler config, last outcome, and stored backup files.
func (s *Store) BackupStatus() BackupStatus {
	cfg := s.GetBackupConfig()
	files, _ := s.ListBackups()
	var total int64
	for _, f := range files {
		total += f.SizeBytes
	}

	s.backupStateMu.Lock()
	lastAt := s.lastBackupAt
	lastOk := s.lastBackupOk
	lastErr := s.lastBackupErr
	running := s.backupRunning
	s.backupStateMu.Unlock()

	if lastAt == "" {
		lastAt = s.GetSettingDefault("db_backup_last_at", "")
		if lastAt == "" && len(files) > 0 {
			lastAt = files[0].CreatedAt
		}
	}
	if lastErr == "" {
		lastErr = s.GetSettingDefault("db_backup_last_err", "")
		if lastErr == "" && lastAt != "" {
			lastOk = true
		}
	}

	return BackupStatus{
		Enabled:       cfg.Enabled,
		Dir:           cfg.Dir,
		IntervalHours: cfg.IntervalHours,
		RetainDays:    cfg.RetainDays,
		MaxFiles:      cfg.MaxFiles,
		LastBackupAt:  lastAt,
		LastBackupOk:  lastOk,
		LastError:     lastErr,
		Running:       running,
		Count:         len(files),
		TotalBytes:    total,
		Files:         files,
	}
}

// DBRuntimeInfo reports database driver, target, concurrency parameters, and backup status.
func (s *Store) DBRuntimeInfo() map[string]any {
	s.mu.RLock()
	dbType := s.dbType
	target := s.dbTarget
	s.mu.RUnlock()

	info := map[string]any{
		"db_type":        dbType,
		"dialect":        dbType,
		"status":         "active",
		"target":         target,
		"backup":         s.BackupStatus(),
	}
	if dbType == "mysql" {
		info["max_open_conns"] = 32
		info["concurrency_mode"] = "connection_pool"
	} else {
		info["max_open_conns"] = 1
		info["journal_mode"] = "WAL"
		info["busy_timeout_ms"] = 15000
		info["concurrency_mode"] = "single_writer_wal"
	}
	return info
}

// ensure backupStateMu type is referenced properly when compiling standalone
var _ sync.Mutex
