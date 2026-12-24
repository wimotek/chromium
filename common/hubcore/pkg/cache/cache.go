package cache

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
	_ "modernc.org/sqlite"
)

// Config defines Redis + SQLite fallback cache configuration.
type Config struct {
	RedisURL     string
	SQLitePath   string
	KeyPrefix    string
	ConfigSource string // "default", "env", "bootstrap"
	ProbePeriod  time.Duration
}

// RedisParams represents structured Redis connection fields for Admin UI forms.
type RedisParams struct {
	Host        string `json:"host"`
	Port        int    `json:"port"`
	DB          int    `json:"db"`
	Username    string `json:"username"`
	Password    string `json:"password,omitempty"`
	HasPassword bool   `json:"has_password"`
	TLS         bool   `json:"tls"`
	KeyPrefix   string `json:"key_prefix"`
}

// RedisInfo captures live Redis server diagnostics returned by INFO/DBSIZE/PING.
type RedisInfo struct {
	Version          string `json:"redis_version,omitempty"`
	UsedMemoryHuman  string `json:"used_memory_human,omitempty"`
	ConnectedClients int64  `json:"connected_clients"`
	DBSize           int64  `json:"dbsize"`
	UptimeSeconds    int64  `json:"uptime_in_seconds"`
	LatencyMs        int64  `json:"latency_ms"`
}

// SQLiteCacheInfo captures local SQLite fallback store counts.
type SQLiteCacheInfo struct {
	Entries        int64  `json:"entries"`
	BufferedHashes int64  `json:"buffered_hashes"`
	RateCounters   int64  `json:"rate_counters"`
	DBPath         string `json:"db_path"`
}

// CacheStats summarizes hit/miss/fallback counters.
type CacheStats struct {
	Hits            int64 `json:"hits"`
	Misses          int64 `json:"misses"`
	Fallbacks       int64 `json:"fallbacks"`
	SQLiteFallbacks int64 `json:"sqlite_fallbacks"`
}

// Status reports current cache backend health, configuration, and fallback state.
type Status struct {
	Backend          string          `json:"backend"`        // "redis" or "sqlite"
	ActiveBackend    string          `json:"active_backend"` // "redis" or "sqlite_cache"
	EngineState      string          `json:"engine_state"`   // "redis", "degraded", or "sqlite_cache"
	EngineLabel      string          `json:"engine_label"`
	Degraded         bool            `json:"degraded"`
	ConfigSource     string          `json:"config_source"`
	KeyPrefix        string          `json:"key_prefix"`
	DefaultKeyPrefix string          `json:"default_key_prefix"`
	HasRedisLib      bool            `json:"has_redis_lib"`
	RedisConfigured  bool            `json:"redis_configured"`
	RedisEnabled     bool            `json:"redis_enabled"`
	RedisHealthy     bool            `json:"redis_healthy"`
	RedisConnected   bool            `json:"redis_connected"`
	RedisURLMasked   string          `json:"redis_url_masked"`
	RedisParams      RedisParams     `json:"redis_params"`
	RedisInfo        *RedisInfo      `json:"redis_info,omitempty"`
	ProbeCooldownSec int             `json:"probe_cooldown_sec"`
	NextProbeInSec   int             `json:"next_probe_in_sec"`
	SQLitePath       string          `json:"sqlite_path"`
	SQLiteCache      SQLiteCacheInfo `json:"sqlite_cache"`
	LastError        string          `json:"last_error,omitempty"`
	ActiveWSConns    int             `json:"active_ws_conns"`
	Hits             int64           `json:"hits"`
	Misses           int64           `json:"misses"`
	FallbackCount    int64           `json:"fallback_count"`
	HitRate          float64         `json:"hit_rate"`
	Stats            CacheStats      `json:"stats"`
	Usages           []string        `json:"usages"`
}

// BuildRedisURL constructs a properly escaped redis:// or rediss:// URL from structured parameters.
func BuildRedisURL(p RedisParams) string {
	host := strings.TrimSpace(p.Host)
	if host == "" {
		return ""
	}
	port := p.Port
	if port <= 0 {
		port = 6379
	}
	db := p.DB
	if db < 0 {
		db = 0
	}
	scheme := "redis"
	if p.TLS {
		scheme = "rediss"
	}
	u := &url.URL{
		Scheme: scheme,
		Host:   net.JoinHostPort(host, strconv.Itoa(port)),
		Path:   "/" + strconv.Itoa(db),
	}
	if p.Username != "" || p.Password != "" {
		if p.Password != "" {
			u.User = url.UserPassword(p.Username, p.Password)
		} else {
			u.User = url.User(p.Username)
		}
	}
	return u.String()
}

// ParseRedisParams extracts non-sensitive structured connection fields from a Redis URL.
func ParseRedisParams(redisURL, keyPrefix string) RedisParams {
	p := RedisParams{
		Port:      6379,
		DB:        0,
		KeyPrefix: keyPrefix,
	}
	raw := strings.TrimSpace(redisURL)
	if raw == "" {
		return p
	}
	u, err := url.Parse(raw)
	if err != nil {
		return p
	}
	p.TLS = strings.EqualFold(u.Scheme, "rediss")
	p.Host = u.Hostname()
	if portStr := u.Port(); portStr != "" {
		if n, err := strconv.Atoi(portStr); err == nil && n > 0 {
			p.Port = n
		}
	}
	if dbStr := strings.TrimPrefix(u.Path, "/"); dbStr != "" {
		if n, err := strconv.Atoi(dbStr); err == nil && n >= 0 {
			p.DB = n
		}
	}
	if u.User != nil {
		p.Username = u.User.Username()
		if pw, has := u.User.Password(); has && pw != "" {
			p.HasPassword = true
		}
	}
	return p
}

// MaskRedisURL redacts passwords before returning Redis URLs to any API or UI response.
func MaskRedisURL(redisURL string) string {
	raw := strings.TrimSpace(redisURL)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "***"
	}
	if u.User != nil {
		if _, has := u.User.Password(); has {
			u.User = url.UserPassword(u.User.Username(), "******")
		}
	}
	return u.String()
}

// Manager implements a resilient dual-backend cache with automatic Redis -> SQLite WAL failover.
type Manager struct {
	mu            sync.RWMutex
	cfg           Config
	defaultPrefix string
	rdb           *redis.Client
	sdb           *sql.DB
	sqliteMu      sync.Mutex
	redisHealthy  bool
	lastErr       string
	lastProbeAt   time.Time
	wsMu          sync.Mutex
	wsConns       map[string]int
	hits          atomic.Int64
	misses        atomic.Int64
	fallbacks     atomic.Int64
	stopCh        chan struct{}
}

// NewManager initializes the SQLite fallback store and optionally connects to Redis.
func NewManager(cfg Config) (*Manager, error) {
	if cfg.SQLitePath == "" {
		cfg.SQLitePath = "/data/cache.db"
	}
	if cfg.KeyPrefix == "" {
		cfg.KeyPrefix = "wmtk:"
	}
	if cfg.ConfigSource == "" {
		if strings.TrimSpace(cfg.RedisURL) != "" {
			cfg.ConfigSource = "env"
		} else {
			cfg.ConfigSource = "default"
		}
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
		cfg:           cfg,
		defaultPrefix: cfg.KeyPrefix,
		sdb:           sdb,
		wsConns:       make(map[string]int),
		stopCh:        make(chan struct{}),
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
	m.lastProbeAt = time.Now()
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
	if strings.HasPrefix(strings.ToLower(urlStr), "rediss://") && opt.TLSConfig == nil {
		opt.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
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
	m.lastProbeAt = time.Now()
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
	m.mu.RLock()
	prefix := m.cfg.KeyPrefix
	m.mu.RUnlock()
	return prefix + k
}

// CurrentPassword returns the currently configured Redis password (server-side only, for preserve-on-edit).
func (m *Manager) CurrentPassword() string {
	m.mu.RLock()
	raw := strings.TrimSpace(m.cfg.RedisURL)
	m.mu.RUnlock()
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return ""
	}
	pw, _ := u.User.Password()
	return pw
}

// CurrentRedisURL returns the active configured Redis URL (server-side only).
func (m *Manager) CurrentRedisURL() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return strings.TrimSpace(m.cfg.RedisURL)
}

// CurrentKeyPrefix returns the active key prefix.
func (m *Manager) CurrentKeyPrefix() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg.KeyPrefix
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
	m.fallbacks.Add(1)
	m.mu.Lock()
	m.redisHealthy = false
	m.lastErr = err.Error()
	m.mu.Unlock()
}

// Reload switches or reinitializes the Redis connection dynamically without restart.
func (m *Manager) Reload(redisURL string) Status {
	m.mu.Lock()
	m.cfg.RedisURL = strings.TrimSpace(redisURL)
	if m.cfg.RedisURL != "" {
		m.cfg.ConfigSource = "bootstrap"
	} else {
		m.cfg.ConfigSource = "default"
	}
	m.initRedisLocked(m.cfg.RedisURL)
	m.mu.Unlock()
	return m.Status()
}

// ReloadConfig dynamically updates Redis URL, key prefix, and config source without restart.
func (m *Manager) ReloadConfig(redisURL, keyPrefix, source string) Status {
	m.mu.Lock()
	m.cfg.RedisURL = strings.TrimSpace(redisURL)
	if strings.TrimSpace(keyPrefix) != "" {
		m.cfg.KeyPrefix = strings.TrimSpace(keyPrefix)
	}
	if source != "" {
		m.cfg.ConfigSource = source
	}
	m.initRedisLocked(m.cfg.RedisURL)
	m.mu.Unlock()
	return m.Status()
}

// Reconnect immediately probes the currently configured Redis connection.
func (m *Manager) Reconnect() Status {
	m.probeRedis()
	return m.Status()
}

// TestTarget verifies connectivity to a candidate Redis URL and returns server diagnostics.
func (m *Manager) TestTarget(redisURL string) (bool, string, int64) {
	ok, msg, latency, _ := m.TestTargetDetailed(redisURL)
	return ok, msg, latency
}

// TestTargetDetailed verifies connectivity to a candidate Redis URL and returns optional RedisInfo.
func (m *Manager) TestTargetDetailed(redisURL string) (bool, string, int64, *RedisInfo) {
	urlStr := strings.TrimSpace(redisURL)
	if urlStr == "" {
		return true, "Empty Redis URL: SQLite WAL local cache mode active", 0, nil
	}
	opt, err := redis.ParseURL(urlStr)
	if err != nil {
		return false, fmt.Sprintf("Invalid Redis URL: %v", err), 0, nil
	}
	opt.DialTimeout = 2 * time.Second
	opt.ReadTimeout = 2 * time.Second
	if strings.HasPrefix(strings.ToLower(urlStr), "rediss://") && opt.TLSConfig == nil {
		opt.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	client := redis.NewClient(opt)
	defer client.Close()

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		return false, err.Error(), 0, nil
	}
	latency := time.Since(start).Milliseconds()
	info := collectRedisInfo(ctx, client, latency)
	return true, "PONG", latency, info
}

func collectRedisInfo(ctx context.Context, client *redis.Client, latencyMs int64) *RedisInfo {
	ri := &RedisInfo{LatencyMs: latencyMs}
	if dbSize, err := client.DBSize(ctx).Result(); err == nil {
		ri.DBSize = dbSize
	}
	if raw, err := client.Info(ctx, "server", "memory", "clients").Result(); err == nil {
		for _, line := range strings.Split(raw, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			k, v, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			switch k {
			case "redis_version":
				ri.Version = v
			case "used_memory_human":
				ri.UsedMemoryHuman = v
			case "connected_clients":
				ri.ConnectedClients, _ = strconv.ParseInt(v, 10, 64)
			case "uptime_in_seconds":
				ri.UptimeSeconds, _ = strconv.ParseInt(v, 10, 64)
			}
		}
	}
	return ri
}

func (m *Manager) sqliteCounts() SQLiteCacheInfo {
	info := SQLiteCacheInfo{DBPath: m.cfg.SQLitePath}
	m.sqliteMu.Lock()
	defer m.sqliteMu.Unlock()
	now := time.Now().Unix()
	_ = m.sdb.QueryRow(`SELECT COUNT(*) FROM kv_cache WHERE expires_at = 0 OR expires_at >= ?`, now).Scan(&info.Entries)
	_ = m.sdb.QueryRow(`SELECT COUNT(*) FROM hash_cache`).Scan(&info.BufferedHashes)
	_ = m.sdb.QueryRow(`SELECT COUNT(*) FROM rate_counters WHERE expires_at >= ?`, now).Scan(&info.RateCounters)
	return info
}

// Status returns the current cache runtime status with rich diagnostics for admin consoles.
func (m *Manager) Status() Status {
	m.mu.RLock()
	redisURL := strings.TrimSpace(m.cfg.RedisURL)
	redisEnabled := redisURL != ""
	redisHealthy := m.redisHealthy && m.rdb != nil
	rdb := m.rdb
	lastErr := m.lastErr
	sqlitePath := m.cfg.SQLitePath
	keyPrefix := m.cfg.KeyPrefix
	configSource := m.cfg.ConfigSource
	probePeriod := m.cfg.ProbePeriod
	lastProbeAt := m.lastProbeAt
	m.mu.RUnlock()

	backend := "sqlite"
	activeBackend := "sqlite_cache"
	engineState := "sqlite_cache"
	engineLabel := "SQLite WAL Cache"
	degraded := false
	if redisHealthy {
		backend = "redis"
		activeBackend = "redis"
		engineState = "redis"
		engineLabel = "Redis Cluster Cache"
	} else if redisEnabled {
		degraded = true
		engineState = "degraded"
		engineLabel = "Redis Degraded (SQLite WAL Fallback)"
	}

	var redisInfo *RedisInfo
	if redisHealthy && rdb != nil {
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
		if err := rdb.Ping(ctx).Err(); err == nil {
			redisInfo = collectRedisInfo(ctx, rdb, time.Since(start).Milliseconds())
		} else {
			m.tripCircuit(err)
			redisHealthy = false
			backend = "sqlite"
			activeBackend = "sqlite_cache"
			degraded = true
			engineState = "degraded"
			engineLabel = "Redis Degraded (SQLite WAL Fallback)"
			lastErr = err.Error()
		}
		cancel()
	}

	nextProbe := 0
	if redisEnabled && !redisHealthy {
		elapsed := time.Since(lastProbeAt)
		if elapsed < probePeriod {
			nextProbe = int((probePeriod - elapsed).Seconds())
		}
	}

	m.wsMu.Lock()
	totalWS := 0
	for _, n := range m.wsConns {
		totalWS += n
	}
	m.wsMu.Unlock()

	hits := m.hits.Load()
	misses := m.misses.Load()
	fb := m.fallbacks.Load()
	hitRate := 0.0
	if total := hits + misses; total > 0 {
		hitRate = float64(hits) / float64(total) * 100.0
	}

	return Status{
		Backend:          backend,
		ActiveBackend:    activeBackend,
		EngineState:      engineState,
		EngineLabel:      engineLabel,
		Degraded:         degraded,
		ConfigSource:     configSource,
		KeyPrefix:        keyPrefix,
		DefaultKeyPrefix: m.defaultPrefix,
		HasRedisLib:      true,
		RedisConfigured:  redisEnabled,
		RedisEnabled:     redisEnabled,
		RedisHealthy:     redisHealthy,
		RedisConnected:   redisHealthy,
		RedisURLMasked:   MaskRedisURL(redisURL),
		RedisParams:      ParseRedisParams(redisURL, keyPrefix),
		RedisInfo:        redisInfo,
		ProbeCooldownSec: int(probePeriod.Seconds()),
		NextProbeInSec:   nextProbe,
		SQLitePath:       sqlitePath,
		SQLiteCache:      m.sqliteCounts(),
		LastError:        lastErr,
		ActiveWSConns:    totalWS,
		Hits:             hits,
		Misses:           misses,
		FallbackCount:    fb,
		HitRate:          hitRate,
		Stats: CacheStats{
			Hits:            hits,
			Misses:          misses,
			Fallbacks:       fb,
			SQLiteFallbacks: fb,
		},
		Usages: []string{
			"rate_limiting",
			"auth_bruteforce_guard",
			"captcha_challenge",
			"oidc_pkce_state_and_pending_profile",
			"mcp_sticky_sessions",
			"cdp_circuit_breaker_state",
			"traffic_micro_batching",
		},
	}
}

// FlushPrefix removes all keys scoped to the configured KeyPrefix (or subPrefix).
func (m *Manager) FlushPrefix(ctx context.Context, subPrefix string) (int64, error) {
	fullPrefix := m.key(subPrefix)
	var removed int64

	if rdb := m.activeRedis(); rdb != nil {
		var cursor uint64
		for {
			keys, next, err := rdb.Scan(ctx, cursor, fullPrefix+"*", 200).Result()
			if err != nil {
				m.tripCircuit(err)
				break
			}
			if len(keys) > 0 {
				if n, err := rdb.Del(ctx, keys...).Result(); err == nil {
					removed += n
				}
			}
			cursor = next
			if cursor == 0 {
				break
			}
		}
	}

	m.sqliteMu.Lock()
	likePattern := fullPrefix + "%"
	if res, err := m.sdb.Exec(`DELETE FROM kv_cache WHERE k LIKE ?`, likePattern); err == nil {
		if n, err := res.RowsAffected(); err == nil {
			removed += n
		}
	}
	if res, err := m.sdb.Exec(`DELETE FROM hash_cache WHERE hkey LIKE ?`, likePattern); err == nil {
		if n, err := res.RowsAffected(); err == nil {
			removed += n
		}
	}
	if res, err := m.sdb.Exec(`DELETE FROM rate_counters WHERE k LIKE ?`, m.key("rl:"+subPrefix)+"%"); err == nil {
		if n, err := res.RowsAffected(); err == nil {
			removed += n
		}
	}
	m.sqliteMu.Unlock()
	return removed, nil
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
			m.hits.Add(1)
			return true, json.Unmarshal([]byte(s), dst)
		}
		if err == redis.Nil {
			m.misses.Add(1)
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
		m.misses.Add(1)
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if exp > 0 && exp < now {
		_ = m.Delete(ctx, k)
		m.misses.Add(1)
		return false, nil
	}
	m.hits.Add(1)
	return true, json.Unmarshal([]byte(raw), dst)
}

// GetAndDeleteJSON atomically reads and removes a single-use JSON entry (used for OIDC pending state/profile).
func (m *Manager) GetAndDeleteJSON(ctx context.Context, k string, dst any) (bool, error) {
	fk := m.key(k)
	if rdb := m.activeRedis(); rdb != nil {
		s, err := rdb.GetDel(ctx, fk).Result()
		if err == nil {
			m.hits.Add(1)
			return true, json.Unmarshal([]byte(s), dst)
		}
		if err == redis.Nil {
			m.misses.Add(1)
			return false, nil
		}
		// Fallback for older Redis (< 6.2) without GETDEL using a TxPipeline.
		if strings.Contains(strings.ToLower(err.Error()), "unknown command") {
			pipe := rdb.TxPipeline()
			getCmd := pipe.Get(ctx, fk)
			pipe.Del(ctx, fk)
			_, perr := pipe.Exec(ctx)
			if perr == redis.Nil {
				m.misses.Add(1)
				return false, nil
			}
			if perr == nil {
				val, gerr := getCmd.Result()
				if gerr == nil {
					m.hits.Add(1)
					return true, json.Unmarshal([]byte(val), dst)
				}
				if gerr == redis.Nil {
					m.misses.Add(1)
					return false, nil
				}
			}
		} else {
			m.tripCircuit(err)
		}
	}

	now := time.Now().Unix()
	m.sqliteMu.Lock()
	defer m.sqliteMu.Unlock()
	tx, err := m.sdb.Begin()
	if err != nil {
		return false, err
	}
	var raw string
	var exp int64
	err = tx.QueryRow(`SELECT v, expires_at FROM kv_cache WHERE k = ?`, fk).Scan(&raw, &exp)
	if err == sql.ErrNoRows {
		_ = tx.Rollback()
		m.misses.Add(1)
		return false, nil
	}
	if err != nil {
		_ = tx.Rollback()
		return false, err
	}
	_, _ = tx.Exec(`DELETE FROM kv_cache WHERE k = ?`, fk)
	if err := tx.Commit(); err != nil {
		return false, err
	}
	if exp > 0 && exp < now {
		m.misses.Add(1)
		return false, nil
	}
	m.hits.Add(1)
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
