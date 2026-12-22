package cache

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
	_ "modernc.org/sqlite"
)

// Config defines Redis + SQLite fallback cache configuration.
type Config struct {
	RedisURL    string
	SQLitePath  string
	KeyPrefix   string
	ProbePeriod time.Duration
}

// Status reports current cache backend health and fallback state.
type Status struct {
	Backend       string `json:"backend"` // "redis" or "sqlite"
	RedisEnabled  bool   `json:"redis_enabled"`
	RedisHealthy  bool   `json:"redis_healthy"`
	SQLitePath    string `json:"sqlite_path"`
	LastError     string `json:"last_error,omitempty"`
	ActiveWSConns int    `json:"active_ws_conns"`
}

// Manager implements a resilient dual-backend cache with automatic Redis -> SQLite WAL failover.
type Manager struct {
	mu           sync.RWMutex
	cfg          Config
	rdb          *redis.Client
	sdb          *sql.DB
	sqliteMu     sync.Mutex
	redisHealthy bool
	lastErr      string
	wsMu         sync.Mutex
	wsConns      map[string]int
	stopCh       chan struct{}
}

// NewManager initializes the SQLite fallback store and optionally connects to Redis.
func NewManager(cfg Config) (*Manager, error) {
	if cfg.SQLitePath == "" {
		cfg.SQLitePath = "/data/cache.db"
	}
	if cfg.KeyPrefix == "" {
		cfg.KeyPrefix = "wmtk:"
	}
	if cfg.ProbePeriod <= 0 {
		cfg.ProbePeriod = 30 * time.Second
	}

	if err := os.MkdirAll(filepath.Dir(cfg.SQLitePath), 0o755); err != nil {
		return nil, err
	}
	sdb, err := sql.Open("sqlite", cfg.SQLitePath+"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	sdb.SetMaxOpenConns(1)

	schema := `
	CREATE TABLE IF NOT EXISTS kv_cache (
		k TEXT PRIMARY KEY,
		v TEXT NOT NULL,
		expires_at INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE IF NOT EXISTS hash_cache (
		hkey TEXT NOT NULL,
		field TEXT NOT NULL,
		val INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (hkey, field)
	);
	CREATE TABLE IF NOT EXISTS rate_counters (
		k TEXT PRIMARY KEY,
		cnt INTEGER NOT NULL DEFAULT 0,
		expires_at INTEGER NOT NULL
	);
	`
	if _, err := sdb.Exec(schema); err != nil {
		_ = sdb.Close()
		return nil, err
	}

	m := &Manager{
		cfg:     cfg,
		sdb:     sdb,
		wsConns: make(map[string]int),
		stopCh:  make(chan struct{}),
	}
	m.initRedisLocked(cfg.RedisURL)
	go m.maintenanceLoop()
	return m, nil
}

func (m *Manager) initRedisLocked(redisURL string) {
	if m.rdb != nil {
		_ = m.rdb.Close()
		m.rdb = nil
	}
	m.redisHealthy = false
	m.lastErr = ""
	urlStr := strings.TrimSpace(redisURL)
	if urlStr == "" {
		return
	}
	opt, err := redis.ParseURL(urlStr)
	if err != nil {
		m.lastErr = err.Error()
		return
	}
	opt.DialTimeout = 1500 * time.Millisecond
	opt.ReadTimeout = 1500 * time.Millisecond
	opt.WriteTimeout = 1500 * time.Millisecond
	opt.MaxRetries = 1
	client := redis.NewClient(opt)
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		m.lastErr = err.Error()
		m.rdb = client // retain client so background probe can recover
		return
	}
	m.rdb = client
	m.redisHealthy = true
}

func (m *Manager) maintenanceLoop() {
	ticker := time.NewTicker(m.cfg.ProbePeriod)
	defer ticker.Stop()
	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
			m.cleanupExpiredSQLite()
			m.probeRedis()
		}
	}
}

func (m *Manager) probeRedis() {
	m.mu.RLock()
	client := m.rdb
	m.mu.RUnlock()
	if client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	err := client.Ping(ctx).Err()
	m.mu.Lock()
	if err == nil {
		m.redisHealthy = true
		m.lastErr = ""
	} else {
		m.redisHealthy = false
		m.lastErr = err.Error()
	}
	m.mu.Unlock()
}

func (m *Manager) cleanupExpiredSQLite() {
	now := time.Now().Unix()
	m.sqliteMu.Lock()
	defer m.sqliteMu.Unlock()
	_, _ = m.sdb.Exec(`DELETE FROM kv_cache WHERE expires_at > 0 AND expires_at < ?`, now)
	_, _ = m.sdb.Exec(`DELETE FROM rate_counters WHERE expires_at < ?`, now)
}

func (m *Manager) key(k string) string {
	return m.cfg.KeyPrefix + k
}

func (m *Manager) activeRedis() *redis.Client {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.redisHealthy && m.rdb != nil {
		return m.rdb
	}
	return nil
}

func (m *Manager) tripCircuit(err error) {
	if err == nil || err == redis.Nil {
		return
	}
	m.mu.Lock()
	m.redisHealthy = false
	m.lastErr = err.Error()
	m.mu.Unlock()
}

// Reload switches or reinitializes the Redis connection dynamically without restart.
func (m *Manager) Reload(redisURL string) Status {
	m.mu.Lock()
	m.cfg.RedisURL = strings.TrimSpace(redisURL)
	m.initRedisLocked(m.cfg.RedisURL)
	m.mu.Unlock()
	return m.Status()
}

// TestTarget verifies connectivity to a candidate Redis URL.
func (m *Manager) TestTarget(redisURL string) (bool, string, int64) {
	urlStr := strings.TrimSpace(redisURL)
	if urlStr == "" {
		return true, "Empty Redis URL: SQLite WAL local cache mode active", 0
	}
	opt, err := redis.ParseURL(urlStr)
	if err != nil {
		return false, fmt.Sprintf("Invalid Redis URL: %v", err), 0
	}
	opt.DialTimeout = 2 * time.Second
	opt.ReadTimeout = 2 * time.Second
	client := redis.NewClient(opt)
	defer client.Close()

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		return false, err.Error(), 0
	}
	return true, "PONG", time.Since(start).Milliseconds()
}

// Status returns the current cache runtime status.
func (m *Manager) Status() Status {
	m.mu.RLock()
	backend := "sqlite"
	if m.redisHealthy && m.rdb != nil {
		backend = "redis"
	}
	redisEnabled := strings.TrimSpace(m.cfg.RedisURL) != ""
	redisHealthy := m.redisHealthy
	lastErr := m.lastErr
	sqlitePath := m.cfg.SQLitePath
	m.mu.RUnlock()

	m.wsMu.Lock()
	totalWS := 0
	for _, n := range m.wsConns {
		totalWS += n
	}
	m.wsMu.Unlock()

	return Status{
		Backend:       backend,
		RedisEnabled:  redisEnabled,
		RedisHealthy:  redisHealthy,
		SQLitePath:    sqlitePath,
		LastError:     lastErr,
		ActiveWSConns: totalWS,
	}
}

// SetJSON serializes val into JSON and stores it with TTL.
func (m *Manager) SetJSON(ctx context.Context, k string, val any, ttl time.Duration) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	fk := m.key(k)
	if rdb := m.activeRedis(); rdb != nil {
		if err := rdb.Set(ctx, fk, string(raw), ttl).Err(); err == nil {
			return nil
		} else {
			m.tripCircuit(err)
		}
	}
	var exp int64
	if ttl > 0 {
		exp = time.Now().Add(ttl).Unix()
	}
	m.sqliteMu.Lock()
	defer m.sqliteMu.Unlock()
	_, err = m.sdb.Exec(`INSERT OR REPLACE INTO kv_cache (k, v, expires_at) VALUES (?, ?, ?)`, fk, string(raw), exp)
	return err
}

// GetJSON retrieves a JSON-encoded value into dst. Returns (false, nil) if not found or expired.
func (m *Manager) GetJSON(ctx context.Context, k string, dst any) (bool, error) {
	fk := m.key(k)
	if rdb := m.activeRedis(); rdb != nil {
		s, err := rdb.Get(ctx, fk).Result()
		if err == nil {
			return true, json.Unmarshal([]byte(s), dst)
		}
		if err == redis.Nil {
			return false, nil
		}
		m.tripCircuit(err)
	}

	now := time.Now().Unix()
	m.sqliteMu.Lock()
	var raw string
	var exp int64
	err := m.sdb.QueryRow(`SELECT v, expires_at FROM kv_cache WHERE k = ?`, fk).Scan(&raw, &exp)
	m.sqliteMu.Unlock()
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if exp > 0 && exp < now {
		_ = m.Delete(ctx, k)
		return false, nil
	}
	return true, json.Unmarshal([]byte(raw), dst)
}

// Delete removes a key from the active cache backend.
func (m *Manager) Delete(ctx context.Context, k string) error {
	fk := m.key(k)
	if rdb := m.activeRedis(); rdb != nil {
		if err := rdb.Del(ctx, fk).Err(); err != nil {
			m.tripCircuit(err)
		}
	}
	m.sqliteMu.Lock()
	defer m.sqliteMu.Unlock()
	_, err := m.sdb.Exec(`DELETE FROM kv_cache WHERE k = ?`, fk)
	return err
}

// IncrWindow increments a sliding/fixed window counter and returns (currentCount, ttlRemainingSec).
func (m *Manager) IncrWindow(ctx context.Context, k string, window time.Duration) (int64, int64) {
	fk := m.key("rl:" + k)
	if rdb := m.activeRedis(); rdb != nil {
		pipe := rdb.TxPipeline()
		incr := pipe.Incr(ctx, fk)
		ttlCmd := pipe.TTL(ctx, fk)
		if _, err := pipe.Exec(ctx); err == nil {
			cnt := incr.Val()
			rem := ttlCmd.Val()
			if cnt == 1 || rem < 0 {
				_ = rdb.Expire(ctx, fk, window).Err()
				rem = window
			}
			return cnt, int64(rem.Seconds())
		} else {
			m.tripCircuit(err)
		}
	}

	now := time.Now().Unix()
	exp := now + int64(window.Seconds())
	m.sqliteMu.Lock()
	defer m.sqliteMu.Unlock()

	var cur int64
	var curExp int64
	err := m.sdb.QueryRow(`SELECT cnt, expires_at FROM rate_counters WHERE k = ?`, fk).Scan(&cur, &curExp)
	if err == sql.ErrNoRows || curExp < now {
		_, _ = m.sdb.Exec(`INSERT OR REPLACE INTO rate_counters (k, cnt, expires_at) VALUES (?, 1, ?)`, fk, exp)
		return 1, int64(window.Seconds())
	}
	cur++
	_, _ = m.sdb.Exec(`UPDATE rate_counters SET cnt = ? WHERE k = ?`, cur, fk)
	rem := curExp - now
	if rem < 1 {
		rem = 1
	}
	return cur, rem
}

// RecordAuthFailure tracks failed logins per IP and triggers a temporary block after threshold failures.
func (m *Manager) RecordAuthFailure(ctx context.Context, ip string, maxFailures int64, blockTTL time.Duration) (bool, int64) {
	if maxFailures <= 0 {
		maxFailures = 8
	}
	if blockTTL <= 0 {
		blockTTL = 10 * time.Minute
	}
	cnt, _ := m.IncrWindow(ctx, "authfail:"+ip, blockTTL)
	if cnt >= maxFailures {
		_ = m.SetJSON(ctx, "authblock:"+ip, map[string]int64{"until": time.Now().Add(blockTTL).Unix()}, blockTTL)
		return true, int64(blockTTL.Seconds())
	}
	return false, 0
}

// CheckAuthBlock returns (blocked, remainingSeconds).
func (m *Manager) CheckAuthBlock(ctx context.Context, ip string) (bool, int64) {
	var data struct {
		Until int64 `json:"until"`
	}
	ok, err := m.GetJSON(ctx, "authblock:"+ip, &data)
	if err != nil || !ok {
		return false, 0
	}
	rem := data.Until - time.Now().Unix()
	if rem <= 0 {
		return false, 0
	}
	return true, rem
}

// ClearAuthFailures clears failure counters after a successful login.
func (m *Manager) ClearAuthFailures(ctx context.Context, ip string) {
	_ = m.Delete(ctx, "authblock:"+ip)
	fk := m.key("rl:authfail:" + ip)
	if rdb := m.activeRedis(); rdb != nil {
		_ = rdb.Del(ctx, fk).Err()
	}
	m.sqliteMu.Lock()
	_, _ = m.sdb.Exec(`DELETE FROM rate_counters WHERE k = ?`, fk)
	m.sqliteMu.Unlock()
}

// HIncrByBatch atomically increments multiple integer fields in a named hash (used for traffic micro-batching).
func (m *Manager) HIncrByBatch(ctx context.Context, hashKey string, deltas map[string]int64) error {
	if len(deltas) == 0 {
		return nil
	}
	fk := m.key(hashKey)
	if rdb := m.activeRedis(); rdb != nil {
		pipe := rdb.Pipeline()
		for field, delta := range deltas {
			if delta != 0 {
				pipe.HIncrBy(ctx, fk, field, delta)
			}
		}
		if _, err := pipe.Exec(ctx); err == nil {
			return nil
		} else {
			m.tripCircuit(err)
		}
	}

	m.sqliteMu.Lock()
	defer m.sqliteMu.Unlock()
	tx, err := m.sdb.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO hash_cache (hkey, field, val) VALUES (?, ?, ?) ON CONFLICT(hkey, field) DO UPDATE SET val = val + excluded.val`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	for field, delta := range deltas {
		if delta != 0 {
			_, _ = stmt.Exec(fk, field, delta)
		}
	}
	_ = stmt.Close()
	return tx.Commit()
}

// HGetAllInt returns all integer values in a named hash without deleting them.
func (m *Manager) HGetAllInt(ctx context.Context, hashKey string) map[string]int64 {
	fk := m.key(hashKey)
	out := make(map[string]int64)
	if rdb := m.activeRedis(); rdb != nil {
		res, err := rdb.HGetAll(ctx, fk).Result()
		if err == nil {
			for f, v := range res {
				if n, convErr := strconv.ParseInt(v, 10, 64); convErr == nil {
					out[f] = n
				}
			}
			return out
		}
		m.tripCircuit(err)
	}

	m.sqliteMu.Lock()
	defer m.sqliteMu.Unlock()
	rows, err := m.sdb.Query(`SELECT field, val FROM hash_cache WHERE hkey = ?`, fk)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var f string
		var v int64
		if rows.Scan(&f, &v) == nil {
			out[f] = v
		}
	}
	return out
}

// HPopAllInt reads and clears all integer fields in a named hash atomically.
func (m *Manager) HPopAllInt(ctx context.Context, hashKey string) map[string]int64 {
	fk := m.key(hashKey)
	out := make(map[string]int64)
	if rdb := m.activeRedis(); rdb != nil {
		pipe := rdb.TxPipeline()
		getCmd := pipe.HGetAll(ctx, fk)
		pipe.Del(ctx, fk)
		if _, err := pipe.Exec(ctx); err == nil {
			for f, v := range getCmd.Val() {
				if n, convErr := strconv.ParseInt(v, 10, 64); convErr == nil {
					out[f] = n
				}
			}
			return out
		} else {
			m.tripCircuit(err)
		}
	}

	m.sqliteMu.Lock()
	defer m.sqliteMu.Unlock()
	tx, err := m.sdb.Begin()
	if err != nil {
		return out
	}
	rows, err := tx.Query(`SELECT field, val FROM hash_cache WHERE hkey = ?`, fk)
	if err != nil {
		_ = tx.Rollback()
		return out
	}
	for rows.Next() {
		var f string
		var v int64
		if rows.Scan(&f, &v) == nil {
			out[f] = v
		}
	}
	rows.Close()
	_, _ = tx.Exec(`DELETE FROM hash_cache WHERE hkey = ?`, fk)
	_ = tx.Commit()
	return out
}

// AcquireWSConn enforces per-IP WebSocket concurrency limits.
func (m *Manager) AcquireWSConn(ip string, maxPerIP int) bool {
	if maxPerIP <= 0 {
		maxPerIP = 32
	}
	m.wsMu.Lock()
	defer m.wsMu.Unlock()
	if m.wsConns[ip] >= maxPerIP {
		return false
	}
	m.wsConns[ip]++
	return true
}

// ReleaseWSConn decrements the active WebSocket count for an IP.
func (m *Manager) ReleaseWSConn(ip string) {
	m.wsMu.Lock()
	defer m.wsMu.Unlock()
	if m.wsConns[ip] <= 1 {
		delete(m.wsConns, ip)
	} else {
		m.wsConns[ip]--
	}
}

// Close shuts down background maintenance and closes database/Redis clients.
func (m *Manager) Close() {
	select {
	case <-m.stopCh:
	default:
		close(m.stopCh)
	}
	m.mu.Lock()
	if m.rdb != nil {
		_ = m.rdb.Close()
		m.rdb = nil
	}
	m.mu.Unlock()
	if m.sdb != nil {
		_ = m.sdb.Close()
	}
}
