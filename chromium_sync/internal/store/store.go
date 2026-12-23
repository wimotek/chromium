package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "github.com/go-sql-driver/mysql"
	"github.com/wimotek/chromium-sync-hub/internal/config"
	"github.com/wimotek/hubcore/pkg/chromiumsync"
	"github.com/wimotek/hubcore/pkg/edgeagent"
	"github.com/wimotek/hubcore/pkg/oidcauth"
	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

// Node represents a row in the `nodes` table (100% compatible with Vue 3 frontend).
type Node struct {
	ID                  int64  `json:"id"`
	Name                string `json:"name"`
	GroupName           string `json:"group_name"`
	Enabled             int    `json:"enabled"`
	ApprovalStatus      string `json:"approval_status"`
	ConnType            string `json:"conn_type"`
	NodeUUID            string `json:"node_uuid"`
	Fingerprint         string `json:"fingerprint"`
	CreatedAt           string `json:"created_at"`
	IsSource            int    `json:"is_source"`
	IsLocal             int    `json:"is_local"`
	DirectHost          string `json:"direct_host"`
	SSHHost             string `json:"ssh_host"`
	SSHPort             int    `json:"ssh_port"`
	SSHUser             string `json:"ssh_user"`
	SSHKeyFilename      string `json:"ssh_key_filename"`
	SSHPassword         string `json:"ssh_password"`
	RemoteCDPPort       int    `json:"remote_cdp_port"`
	LocalBindPort       int    `json:"local_bind_port"`
	CookieCount         int    `json:"cookie_count"`
	AutoTunnel          int    `json:"auto_tunnel"`
	Status              string `json:"status"`
	LastSync            string `json:"last_sync"`
	NetworkMode         string `json:"network_mode"`
	RecommendedEndpoint string `json:"recommended_endpoint"`
	WSSEndpoint         string `json:"wss_endpoint"`
	EdgeWSSSecret       string `json:"edge_wss_secret"`
	IPv4Reachable       int    `json:"ipv4_reachable"`
	IPv6Reachable       int    `json:"ipv6_reachable"`
	ClientType          string `json:"client_type"`
	APIEnabled          int    `json:"api_enabled"`
	CDPRxBytes          int64  `json:"cdp_rx_bytes"`
	CDPTxBytes          int64  `json:"cdp_tx_bytes"`
	NetRxBytes          int64  `json:"net_rx_bytes"`
	NetTxBytes          int64  `json:"net_tx_bytes"`
	ActiveCDPStreams    int    `json:"active_cdp_streams"`
	LastMetricsAt       string `json:"last_metrics_at"`
	TunnelActive        bool   `json:"tunnel_active"`
}

// ToDescriptor converts a Node row into a hubcore chromiumsync.NodeDescriptor.
func (n *Node) ToDescriptor() chromiumsync.NodeDescriptor {
	return chromiumsync.NodeDescriptor{
		ID:              n.ID,
		ConnType:        n.ConnType,
		IsLocal:         n.IsLocal != 0,
		DirectHost:      n.DirectHost,
		RemoteCDPPort:   n.RemoteCDPPort,
		LocalBindPort:   n.LocalBindPort,
		NetworkMode:     n.NetworkMode,
		RecommendedAddr: n.RecommendedEndpoint,
	}
}

// SyncPolicy represents a row in `sync_policies`.
type SyncPolicy struct {
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	Enabled         int    `json:"enabled"`
	IntervalMinutes int    `json:"interval_minutes"`
	SyncType        string `json:"sync_type"`
	SourceType      string `json:"source_type"`
	SourceID        int64  `json:"source_id"`
	SourceGroup     string `json:"source_group"`
	TargetType      string `json:"target_type"`
	TargetIDs       string `json:"target_ids"`
	TargetGroup     string `json:"target_group"`
	LastRun         string `json:"last_run"`
	CreatedAt       string `json:"created_at"`
}

// SSHKey represents a row in `ssh_keys`.
type SSHKey struct {
	ID        int64  `json:"id"`
	Filename  string `json:"filename"`
	Remark    string `json:"remark"`
	CreatedAt string `json:"created_at"`
	Size      int64  `json:"size"`
}

// SyncLog represents a row in `sync_logs`.
type SyncLog struct {
	ID          int64   `json:"id"`
	Timestamp   string  `json:"timestamp"`
	SourceNode  string  `json:"source_node"`
	TargetNodes string  `json:"target_nodes"`
	CookieCount int     `json:"cookie_count"`
	Duration    float64 `json:"duration"`
	Status      string  `json:"status"`
	Details     string  `json:"details"`
}

// TrafficStatRow represents a row in `traffic_stats`.
type TrafficStatRow struct {
	ID           int64  `json:"id"`
	NodeID       int64  `json:"node_id"`
	BucketHour   string `json:"bucket_hour"`
	ChannelType  string `json:"channel_type"`
	RxBytes      int64  `json:"rx_bytes"`
	TxBytes      int64  `json:"tx_bytes"`
	RequestCount int64  `json:"request_count"`
	DurationSec  int64  `json:"duration_sec"`
}

// Store encapsulates SQLite WAL or MySQL persistence for the Hub.
type Store struct {
	mu     sync.RWMutex
	db     *sql.DB
	dbType string
}

// Open connects to SQLite WAL or MySQL based on cfg.Bootstrap and applies idempotent schema migrations.
func Open(cfg *config.Config) (*Store, error) {
	s := &Store{}
	if err := s.Connect(cfg.Bootstrap); err != nil {
		return nil, err
	}
	return s, nil
}

// TestDBConnection validates connectivity to SQLite or MySQL without replacing the active Store handle.
func TestDBConnection(b config.BootstrapConfig) (bool, string) {
	db, err := openRawDB(b)
	if err != nil {
		return false, err.Error()
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		return false, err.Error()
	}
	return true, "Database connection succeeded"
}

func openRawDB(b config.BootstrapConfig) (*sql.DB, error) {
	dbType := strings.ToLower(strings.TrimSpace(b.DBType))
	if dbType == "mysql" {
		port := b.MySQLPort
		if port <= 0 {
			port = 3306
		}
		dsn := fmt.Sprintf("%s:%s@tcp(%s:%d)/%s?charset=utf8mb4&parseTime=false&timeout=5s",
			b.MySQLUser, b.MySQLPassword, b.MySQLHost, port, b.MySQLDatabase)
		db, err := sql.Open("mysql", dsn)
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(24)
		db.SetMaxIdleConns(6)
		db.SetConnMaxLifetime(5 * time.Minute)
		return db, nil
	}

	path := b.SQLitePath
	if path == "" {
		path = "/data/app.db"
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(10000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// Connect opens or switches the underlying database and runs migrations + default seeding.
func (s *Store) Connect(b config.BootstrapConfig) error {
	db, err := openRawDB(b)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return err
	}

	dbType := strings.ToLower(strings.TrimSpace(b.DBType))
	if dbType != "mysql" {
		dbType = "sqlite"
	}

	s.mu.Lock()
	if s.db != nil {
		_ = s.db.Close()
	}
	s.db = db
	s.dbType = dbType
	s.mu.Unlock()

	if err := s.migrate(); err != nil {
		return err
	}
	return s.seedDefaults()
}

// DBType returns "sqlite" or "mysql".
func (s *Store) DBType() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.dbType
}

// Close closes the database handle.
func (s *Store) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		_ = s.db.Close()
		s.db = nil
	}
}

func (s *Store) migrate() error {
	s.mu.RLock()
	db := s.db
	isMySQL := s.dbType == "mysql"
	s.mu.RUnlock()

	pk := "INTEGER PRIMARY KEY AUTOINCREMENT"
	textKey := "TEXT PRIMARY KEY"
	if isMySQL {
		pk = "BIGINT PRIMARY KEY AUTO_INCREMENT"
		textKey = "VARCHAR(191) PRIMARY KEY"
	}

	stmts := []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS nodes (
			id %s,
			name VARCHAR(255) NOT NULL,
			group_name VARCHAR(128) DEFAULT '默认分组',
			enabled INTEGER DEFAULT 1,
			approval_status VARCHAR(32) DEFAULT 'approved',
			conn_type VARCHAR(32) DEFAULT 'reverse',
			node_uuid VARCHAR(128) DEFAULT '',
			fingerprint VARCHAR(128) DEFAULT '',
			created_at VARCHAR(64) DEFAULT '',
			is_source INTEGER DEFAULT 0,
			is_local INTEGER DEFAULT 0,
			direct_host VARCHAR(255) DEFAULT '',
			ssh_host VARCHAR(255) DEFAULT '',
			ssh_port INTEGER DEFAULT 22,
			ssh_user VARCHAR(128) DEFAULT 'root',
			ssh_key_filename VARCHAR(255) DEFAULT '',
			ssh_password VARCHAR(255) DEFAULT '',
			remote_cdp_port INTEGER DEFAULT 9222,
			local_bind_port INTEGER DEFAULT 0,
			cookie_count INTEGER DEFAULT 0,
			auto_tunnel INTEGER DEFAULT 1,
			status VARCHAR(32) DEFAULT 'offline',
			last_sync VARCHAR(64) DEFAULT '',
			network_mode VARCHAR(32) DEFAULT 'reverse',
			recommended_endpoint VARCHAR(255) DEFAULT '',
			wss_endpoint VARCHAR(255) DEFAULT '',
			edge_wss_secret VARCHAR(255) DEFAULT '',
			ipv4_reachable INTEGER DEFAULT 0,
			ipv6_reachable INTEGER DEFAULT 0,
			client_type VARCHAR(64) DEFAULT 'docker',
			api_enabled INTEGER DEFAULT 1,
			cdp_rx_bytes BIGINT DEFAULT 0,
			cdp_tx_bytes BIGINT DEFAULT 0,
			net_rx_bytes BIGINT DEFAULT 0,
			net_tx_bytes BIGINT DEFAULT 0,
			active_cdp_streams INTEGER DEFAULT 0,
			last_metrics_at VARCHAR(64) DEFAULT ''
		)`, pk),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS sync_policies (
			id %s,
			name VARCHAR(255) NOT NULL,
			enabled INTEGER DEFAULT 1,
			interval_minutes INTEGER DEFAULT 5,
			sync_type VARCHAR(64) DEFAULT 'smart_merge',
			source_type VARCHAR(32) DEFAULT 'node',
			source_id BIGINT DEFAULT 0,
			source_group VARCHAR(128) DEFAULT '',
			target_type VARCHAR(32) DEFAULT 'all',
			target_ids TEXT,
			target_group VARCHAR(128) DEFAULT '',
			last_run VARCHAR(64) DEFAULT '',
			created_at VARCHAR(64) DEFAULT ''
		)`, pk),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS ssh_keys (
			id %s,
			filename VARCHAR(255) UNIQUE NOT NULL,
			remark VARCHAR(255) DEFAULT '',
			created_at VARCHAR(64) DEFAULT '',
			size BIGINT DEFAULT 0
		)`, pk),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS settings (
			%s %s,
			value TEXT
		)`, s.quoteIdent("key"), textKey),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS sync_logs (
			id %s,
			timestamp VARCHAR(64) DEFAULT '',
			source_node VARCHAR(255) DEFAULT '',
			target_nodes TEXT,
			cookie_count INTEGER DEFAULT 0,
			duration DOUBLE DEFAULT 0,
			status VARCHAR(32) DEFAULT 'success',
			details TEXT
		)`, pk),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS traffic_stats (
			id %s,
			node_id BIGINT NOT NULL,
			bucket_hour VARCHAR(32) NOT NULL,
			channel_type VARCHAR(32) NOT NULL,
			rx_bytes BIGINT DEFAULT 0,
			tx_bytes BIGINT DEFAULT 0,
			request_count BIGINT DEFAULT 0,
			duration_sec BIGINT DEFAULT 0,
			UNIQUE(node_id, bucket_hour, channel_type)
		)`, pk),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS user_oauth_identities (
			id %s,
			user_id BIGINT NOT NULL DEFAULT 1,
			provider VARCHAR(64) NOT NULL,
			provider_sub VARCHAR(191) NOT NULL,
			email VARCHAR(255) DEFAULT '',
			linked_at VARCHAR(64) DEFAULT '',
			UNIQUE(provider, provider_sub)
		)`, pk),
	}

	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("migrate failed: %w", err)
		}
	}
	return nil
}

func (s *Store) quoteIdent(name string) string {
	if s.dbType == "mysql" {
		return "`" + name + "`"
	}
	return `"` + name + `"`
}

func (s *Store) seedDefaults() error {
	defaults := map[string]string{
		"admin_username":         "admin",
		"admin_password_hash":    "",
		"api_key":                edgeagent.GeneratePrefixedToken("wmtk_api_", 20),
		"node_join_token":        edgeagent.GeneratePrefixedToken("wmtk_join_", 20),
		"remote_api_enabled":     "1",
		"tofu_mode":              "manual", // "manual" or "auto"
		"tofu_auto_reject_mins":  "60",
		"tofu_notify_pending":    "1",
		"cookie_domain_mode":     "all",
		"cookie_domain_list":     "[]",
		"cookie_cleanup_enabled": "0",
		"cookie_cleanup_days":    "30",
		"cookie_cleanup_domains": "[]",
		"cookie_cleanup_keywords": "[]",
		"cookie_cleanup_session": "0",
		"notify_email_enabled":   "0",
		"notify_smtp_host":       "",
		"notify_smtp_port":       "465",
		"notify_smtp_user":       "",
		"notify_smtp_pass":       "",
		"notify_email_to":        "",
		"notify_serverchan_enabled": "0",
		"notify_serverchan_key":  "",
		"notify_on_offline":          "1",
		"notify_on_sync_fail":        "1",
		"oauth_issuer":               "",
		"oauth_client_id":            "",
		"oauth_client_secret":        "",
		"oauth_redirect_uri":         "",
		"router_default_strategy":    "health_first",
		"router_failure_threshold":   "3",
		"router_open_cooldown_sec":   "30",
		"router_probe_timeout_sec":   "3",
		"router_sticky_ttl_min":      "30",
		"router_enable_pre_probe":    "1",
		"router_enable_circuit":      "1",
		"router_enable_stickiness":   "1",
	}

	for k, v := range defaults {
		if _, ok := s.GetSetting(k); !ok {
			_ = s.SetSetting(k, v)
		}
	}

	// Ensure at least one default smart_merge policy exists on fresh DB
	policies, err := s.ListSyncPolicies()
	if err == nil && len(policies) == 0 {
		_, _ = s.CreateSyncPolicy(SyncPolicy{
			Name:            "全局智能合并同步 (Smart Merge)",
			Enabled:         1,
			IntervalMinutes: 5,
			SyncType:        "smart_merge",
			SourceType:      "all",
			TargetType:      "all",
			TargetIDs:       "[]",
			CreatedAt:       nowStr(),
		})
	}
	return nil
}

func nowStr() string {
	return time.Now().Format("2006-01-02 15:04:05")
}

// GetSetting fetches a single key from `settings`.
func (s *Store) GetSetting(key string) (string, bool) {
	s.mu.RLock()
	db := s.db
	kCol := s.quoteIdent("key")
	s.mu.RUnlock()

	var val sql.NullString
	err := db.QueryRow(fmt.Sprintf(`SELECT value FROM settings WHERE %s = ?`, kCol), key).Scan(&val)
	if err != nil {
		return "", false
	}
	return val.String, true
}

// GetSettingDefault returns value or fallback.
func (s *Store) GetSettingDefault(key, def string) string {
	if v, ok := s.GetSetting(key); ok {
		return v
	}
	return def
}

// SetSetting upserts a single setting key.
func (s *Store) SetSetting(key, value string) error {
	s.mu.RLock()
	db := s.db
	isMySQL := s.dbType == "mysql"
	kCol := s.quoteIdent("key")
	s.mu.RUnlock()

	if isMySQL {
		_, err := db.Exec(fmt.Sprintf(`INSERT INTO settings (%s, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`, kCol), key, value)
		return err
	}
	_, err := db.Exec(fmt.Sprintf(`INSERT OR REPLACE INTO settings (%s, value) VALUES (?, ?)`, kCol), key, value)
	return err
}

// SetSettingsBatch upserts multiple settings keys.
func (s *Store) SetSettingsBatch(kv map[string]string) error {
	for k, v := range kv {
		if err := s.SetSetting(k, v); err != nil {
			return err
		}
	}
	return nil
}

// GetAllSettings returns a map of all settings.
func (s *Store) GetAllSettings() map[string]string {
	s.mu.RLock()
	db := s.db
	kCol := s.quoteIdent("key")
	s.mu.RUnlock()

	out := make(map[string]string)
	rows, err := db.Query(fmt.Sprintf(`SELECT %s, value FROM settings`, kCol))
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var v sql.NullString
		if rows.Scan(&k, &v) == nil {
			out[k] = v.String
		}
	}
	return out
}

// IsSetupRequired returns true if no admin password has been configured yet.
func (s *Store) IsSetupRequired(cfg *config.Config) bool {
	if !cfg.Bootstrap.SetupCompleted {
		hash := strings.TrimSpace(s.GetSettingDefault("admin_password_hash", ""))
		return hash == ""
	}
	return false
}

// SetAdminCredentials hashes and stores the admin username and bcrypt password hash.
func (s *Store) SetAdminCredentials(username, plainPassword string) error {
	if strings.TrimSpace(username) == "" {
		username = "admin"
	}
	if err := s.SetSetting("admin_username", strings.TrimSpace(username)); err != nil {
		return err
	}
	if plainPassword != "" {
		hash, err := bcrypt.GenerateFromPassword([]byte(plainPassword), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		return s.SetSetting("admin_password_hash", string(hash))
	}
	return nil
}

// VerifyAdminPassword validates username and password against bcrypt hash.
func (s *Store) VerifyAdminPassword(username, plainPassword string) bool {
	expectedUser := s.GetSettingDefault("admin_username", "admin")
	hash := s.GetSettingDefault("admin_password_hash", "")
	if hash == "" || strings.TrimSpace(username) != expectedUser {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(plainPassword)) == nil
}

// GetCookiePolicy constructs chromiumsync.CookiePolicyConfig from DB settings.
func (s *Store) GetCookiePolicy() chromiumsync.CookiePolicyConfig {
	var domainList, cleanupDomains, cleanupKeywords []string
	_ = json.Unmarshal([]byte(s.GetSettingDefault("cookie_domain_list", "[]")), &domainList)
	_ = json.Unmarshal([]byte(s.GetSettingDefault("cookie_cleanup_domains", "[]")), &cleanupDomains)
	_ = json.Unmarshal([]byte(s.GetSettingDefault("cookie_cleanup_keywords", "[]")), &cleanupKeywords)
	days, _ := strconv.Atoi(s.GetSettingDefault("cookie_cleanup_days", "30"))
	return chromiumsync.CookiePolicyConfig{
		DomainMode:        s.GetSettingDefault("cookie_domain_mode", "all"),
		DomainList:        domainList,
		CleanupEnabled:    s.GetSettingDefault("cookie_cleanup_enabled", "0") == "1",
		CleanupMaxAgeDays: days,
		CleanupDomains:    cleanupDomains,
		CleanupKeywords:   cleanupKeywords,
		CleanupSession:    s.GetSettingDefault("cookie_cleanup_session", "0") == "1",
	}
}

const nodeColumns = `id, name, group_name, enabled, approval_status, conn_type, node_uuid, fingerprint,
	created_at, is_source, is_local, direct_host, ssh_host, ssh_port, ssh_user, ssh_key_filename,
	ssh_password, remote_cdp_port, local_bind_port, cookie_count, auto_tunnel, status, last_sync,
	network_mode, recommended_endpoint, wss_endpoint, edge_wss_secret, ipv4_reachable, ipv6_reachable,
	client_type, api_enabled, cdp_rx_bytes, cdp_tx_bytes, net_rx_bytes, net_tx_bytes, active_cdp_streams, last_metrics_at`

func scanNode(scanner interface{ Scan(dest ...any) error }) (*Node, error) {
	var n Node
	var (
		groupName, approvalStatus, connType, nodeUUID, fp, createdAt sql.NullString
		directHost, sshHost, sshUser, sshKey, sshPass                sql.NullString
		status, lastSync, netMode, recEp, wssEp, wssSec              sql.NullString
		clientType, lastMetricsAt                                    sql.NullString
	)
	err := scanner.Scan(
		&n.ID, &n.Name, &groupName, &n.Enabled, &approvalStatus, &connType, &nodeUUID, &fp,
		&createdAt, &n.IsSource, &n.IsLocal, &directHost, &sshHost, &n.SSHPort, &sshUser, &sshKey,
		&sshPass, &n.RemoteCDPPort, &n.LocalBindPort, &n.CookieCount, &n.AutoTunnel, &status, &lastSync,
		&netMode, &recEp, &wssEp, &wssSec, &n.IPv4Reachable, &n.IPv6Reachable,
		&clientType, &n.APIEnabled, &n.CDPRxBytes, &n.CDPTxBytes, &n.NetRxBytes, &n.NetTxBytes, &n.ActiveCDPStreams, &lastMetricsAt,
	)
	if err != nil {
		return nil, err
	}
	n.GroupName = groupName.String
	if n.GroupName == "" {
		n.GroupName = "默认分组"
	}
	n.ApprovalStatus = approvalStatus.String
	if n.ApprovalStatus == "" {
		n.ApprovalStatus = "approved"
	}
	n.ConnType = connType.String
	n.NodeUUID = nodeUUID.String
	n.Fingerprint = fp.String
	n.CreatedAt = createdAt.String
	n.DirectHost = directHost.String
	n.SSHHost = sshHost.String
	n.SSHUser = sshUser.String
	n.SSHKeyFilename = sshKey.String
	n.SSHPassword = sshPass.String
	n.Status = status.String
	n.LastSync = lastSync.String
	n.NetworkMode = netMode.String
	n.RecommendedEndpoint = recEp.String
	n.WSSEndpoint = wssEp.String
	n.EdgeWSSSecret = wssSec.String
	n.ClientType = clientType.String
	if n.ClientType == "" {
		n.ClientType = "docker"
	}
	n.LastMetricsAt = lastMetricsAt.String
	// Android nodes always lock api_enabled to 0
	if strings.EqualFold(n.ClientType, "android") {
		n.APIEnabled = 0
	}
	return &n, nil
}

// ListNodes returns all nodes ordered by ID ascending.
func (s *Store) ListNodes() ([]Node, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()

	rows, err := db.Query(`SELECT ` + nodeColumns + ` FROM nodes ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Node, 0)
	for rows.Next() {
		n, err := scanNode(rows)
		if err == nil {
			out = append(out, *n)
		}
	}
	return out, nil
}

// GetNode fetches a single node by ID.
func (s *Store) GetNode(id int64) (*Node, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()

	row := db.QueryRow(`SELECT `+nodeColumns+` FROM nodes WHERE id = ?`, id)
	n, err := scanNode(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return n, err
}

// GetNodeByUUID fetches a node by its persistent node_uuid.
func (s *Store) GetNodeByUUID(uuid string) (*Node, error) {
	if strings.TrimSpace(uuid) == "" {
		return nil, nil
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()

	row := db.QueryRow(`SELECT `+nodeColumns+` FROM nodes WHERE node_uuid = ? LIMIT 1`, uuid)
	n, err := scanNode(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return n, err
}

// CreateNode inserts a new node and returns its new ID.
func (s *Store) CreateNode(n Node) (int64, error) {
	if n.GroupName == "" {
		n.GroupName = "默认分组"
	}
	if n.ApprovalStatus == "" {
		n.ApprovalStatus = "approved"
	}
	if n.ConnType == "" {
		n.ConnType = "reverse"
	}
	if n.SSHPort <= 0 {
		n.SSHPort = 22
	}
	if n.RemoteCDPPort <= 0 {
		n.RemoteCDPPort = 9222
	}
	if n.CreatedAt == "" {
		n.CreatedAt = nowStr()
	}
	if n.Status == "" {
		n.Status = "offline"
	}
	if n.ClientType == "" {
		n.ClientType = "docker"
	}
	if strings.EqualFold(n.ClientType, "android") {
		n.APIEnabled = 0
	}

	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()

	res, err := db.Exec(`INSERT INTO nodes (
		name, group_name, enabled, approval_status, conn_type, node_uuid, fingerprint, created_at,
		is_source, is_local, direct_host, ssh_host, ssh_port, ssh_user, ssh_key_filename, ssh_password,
		remote_cdp_port, local_bind_port, cookie_count, auto_tunnel, status, last_sync, network_mode,
		recommended_endpoint, wss_endpoint, edge_wss_secret, ipv4_reachable, ipv6_reachable, client_type, api_enabled
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		n.Name, n.GroupName, n.Enabled, n.ApprovalStatus, n.ConnType, n.NodeUUID, n.Fingerprint, n.CreatedAt,
		n.IsSource, n.IsLocal, n.DirectHost, n.SSHHost, n.SSHPort, n.SSHUser, n.SSHKeyFilename, n.SSHPassword,
		n.RemoteCDPPort, n.LocalBindPort, n.CookieCount, n.AutoTunnel, n.Status, n.LastSync, n.NetworkMode,
		n.RecommendedEndpoint, n.WSSEndpoint, n.EdgeWSSSecret, n.IPv4Reachable, n.IPv6Reachable, n.ClientType, n.APIEnabled,
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdateNode updates editable fields of an existing node.
func (s *Store) UpdateNode(n Node) error {
	if strings.EqualFold(n.ClientType, "android") {
		n.APIEnabled = 0
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()

	_, err := db.Exec(`UPDATE nodes SET
		name=?, group_name=?, enabled=?, approval_status=?, conn_type=?, is_source=?, is_local=?,
		direct_host=?, ssh_host=?, ssh_port=?, ssh_user=?, ssh_key_filename=?, ssh_password=?,
		remote_cdp_port=?, local_bind_port=?, auto_tunnel=?, network_mode=?, recommended_endpoint=?,
		wss_endpoint=?, edge_wss_secret=?, ipv4_reachable=?, ipv6_reachable=?, client_type=?, api_enabled=?
		WHERE id=?`,
		n.Name, n.GroupName, n.Enabled, n.ApprovalStatus, n.ConnType, n.IsSource, n.IsLocal,
		n.DirectHost, n.SSHHost, n.SSHPort, n.SSHUser, n.SSHKeyFilename, n.SSHPassword,
		n.RemoteCDPPort, n.LocalBindPort, n.AutoTunnel, n.NetworkMode, n.RecommendedEndpoint,
		n.WSSEndpoint, n.EdgeWSSSecret, n.IPv4Reachable, n.IPv6Reachable, n.ClientType, n.APIEnabled, n.ID,
	)
	return err
}

// UpdateNodeStatus updates status and optional cookie_count/last_sync.
func (s *Store) UpdateNodeStatus(id int64, status string, cookieCount *int, updateSyncTime bool) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()

	if cookieCount != nil && updateSyncTime {
		_, err := db.Exec(`UPDATE nodes SET status=?, cookie_count=?, last_sync=? WHERE id=?`, status, *cookieCount, nowStr(), id)
		return err
	}
	if cookieCount != nil {
		_, err := db.Exec(`UPDATE nodes SET status=?, cookie_count=? WHERE id=?`, status, *cookieCount, id)
		return err
	}
	_, err := db.Exec(`UPDATE nodes SET status=? WHERE id=?`, status, id)
	return err
}

// UpdateNodeApproval updates approval_status and optional status.
func (s *Store) UpdateNodeApproval(id int64, approvalStatus string) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`UPDATE nodes SET approval_status=? WHERE id=?`, approvalStatus, id)
	return err
}

// UpdateNodeNetwork updates detected NAT/network mode and endpoints.
func (s *Store) UpdateNodeNetwork(id int64, mode, recEp, wssEp string, v4, v6 int) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`UPDATE nodes SET network_mode=?, recommended_endpoint=?, wss_endpoint=?, ipv4_reachable=?, ipv6_reachable=? WHERE id=?`,
		mode, recEp, wssEp, v4, v6, id)
	return err
}

// UpdateNodeTrafficTotals adds traffic deltas and sets active stream count on `nodes`.
func (s *Store) UpdateNodeTrafficTotals(id, cdpRxDelta, cdpTxDelta, netRxDelta, netTxDelta int64, activeStreams *int) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	ts := nowStr()
	if activeStreams != nil {
		_, err := db.Exec(`UPDATE nodes SET
			cdp_rx_bytes = cdp_rx_bytes + ?,
			cdp_tx_bytes = cdp_tx_bytes + ?,
			net_rx_bytes = net_rx_bytes + ?,
			net_tx_bytes = net_tx_bytes + ?,
			active_cdp_streams = ?,
			last_metrics_at = ?
			WHERE id = ?`, cdpRxDelta, cdpTxDelta, netRxDelta, netTxDelta, *activeStreams, ts, id)
		return err
	}
	_, err := db.Exec(`UPDATE nodes SET
		cdp_rx_bytes = cdp_rx_bytes + ?,
		cdp_tx_bytes = cdp_tx_bytes + ?,
		net_rx_bytes = net_rx_bytes + ?,
		net_tx_bytes = net_tx_bytes + ?,
		last_metrics_at = ?
		WHERE id = ?`, cdpRxDelta, cdpTxDelta, netRxDelta, netTxDelta, ts, id)
	return err
}

// UpsertTrafficStat increments hourly traffic bucket in `traffic_stats`.
func (s *Store) UpsertTrafficStat(nodeID int64, bucketHour, channelType string, rxDelta, txDelta, reqDelta, durDelta int64) error {
	s.mu.RLock()
	db := s.db
	isMySQL := s.dbType == "mysql"
	s.mu.RUnlock()

	if isMySQL {
		_, err := db.Exec(`INSERT INTO traffic_stats (node_id, bucket_hour, channel_type, rx_bytes, tx_bytes, request_count, duration_sec)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON DUPLICATE KEY UPDATE
				rx_bytes = rx_bytes + VALUES(rx_bytes),
				tx_bytes = tx_bytes + VALUES(tx_bytes),
				request_count = request_count + VALUES(request_count),
				duration_sec = duration_sec + VALUES(duration_sec)`,
			nodeID, bucketHour, channelType, rxDelta, txDelta, reqDelta, durDelta)
		return err
	}
	_, err := db.Exec(`INSERT INTO traffic_stats (node_id, bucket_hour, channel_type, rx_bytes, tx_bytes, request_count, duration_sec)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(node_id, bucket_hour, channel_type) DO UPDATE SET
			rx_bytes = rx_bytes + excluded.rx_bytes,
			tx_bytes = tx_bytes + excluded.tx_bytes,
			request_count = request_count + excluded.request_count,
			duration_sec = duration_sec + excluded.duration_sec`,
		nodeID, bucketHour, channelType, rxDelta, txDelta, reqDelta, durDelta)
	return err
}

// QueryTrafficStats fetches hourly rows for a node or all nodes.
func (s *Store) QueryTrafficStats(nodeID int64, sinceHour string) ([]TrafficStatRow, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()

	var (
		rows *sql.Rows
		err  error
	)
	if nodeID > 0 {
		rows, err = db.Query(`SELECT id, node_id, bucket_hour, channel_type, rx_bytes, tx_bytes, request_count, duration_sec
			FROM traffic_stats WHERE node_id = ? AND bucket_hour >= ? ORDER BY bucket_hour ASC`, nodeID, sinceHour)
	} else {
		rows, err = db.Query(`SELECT id, node_id, bucket_hour, channel_type, rx_bytes, tx_bytes, request_count, duration_sec
			FROM traffic_stats WHERE bucket_hour >= ? ORDER BY bucket_hour ASC`, sinceHour)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]TrafficStatRow, 0)
	for rows.Next() {
		var r TrafficStatRow
		if rows.Scan(&r.ID, &r.NodeID, &r.BucketHour, &r.ChannelType, &r.RxBytes, &r.TxBytes, &r.RequestCount, &r.DurationSec) == nil {
			out = append(out, r)
		}
	}
	return out, nil
}

// ResetNodeTraffic clears traffic counters for a single node.
func (s *Store) ResetNodeTraffic(nodeID int64) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, _ = db.Exec(`DELETE FROM traffic_stats WHERE node_id = ?`, nodeID)
	_, err := db.Exec(`UPDATE nodes SET cdp_rx_bytes=0, cdp_tx_bytes=0, net_rx_bytes=0, net_tx_bytes=0, active_cdp_streams=0 WHERE id=?`, nodeID)
	return err
}

// DeleteNode deletes a node and its traffic records.
func (s *Store) DeleteNode(id int64) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, _ = db.Exec(`DELETE FROM traffic_stats WHERE node_id = ?`, id)
	_, err := db.Exec(`DELETE FROM nodes WHERE id = ?`, id)
	return err
}

// SetExclusiveSource clears is_source on other nodes and sets it on nodeID.
func (s *Store) SetExclusiveSource(nodeID int64) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, _ = db.Exec(`UPDATE nodes SET is_source = 0`)
	_, err := db.Exec(`UPDATE nodes SET is_source = 1 WHERE id = ?`, nodeID)
	return err
}

// ListNodeGroups returns distinct node group names.
func (s *Store) ListNodeGroups() []string {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()

	rows, err := db.Query(`SELECT DISTINCT group_name FROM nodes WHERE group_name != '' ORDER BY group_name ASC`)
	if err != nil {
		return []string{"默认分组"}
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var g string
		if rows.Scan(&g) == nil && g != "" {
			out = append(out, g)
		}
	}
	if len(out) == 0 {
		out = append(out, "默认分组")
	}
	return out
}

// ListSyncPolicies returns all sync policies.
func (s *Store) ListSyncPolicies() ([]SyncPolicy, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()

	rows, err := db.Query(`SELECT id, name, enabled, interval_minutes, sync_type, source_type, source_id, source_group,
		target_type, target_ids, target_group, last_run, created_at FROM sync_policies ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]SyncPolicy, 0)
	for rows.Next() {
		var p SyncPolicy
		var sg, tids, tg, lr, ca sql.NullString
		if rows.Scan(&p.ID, &p.Name, &p.Enabled, &p.IntervalMinutes, &p.SyncType, &p.SourceType, &p.SourceID,
			&sg, &p.TargetType, &tids, &tg, &lr, &ca) == nil {
			p.SourceGroup = sg.String
			p.TargetIDs = tids.String
			if p.TargetIDs == "" {
				p.TargetIDs = "[]"
			}
			p.TargetGroup = tg.String
			p.LastRun = lr.String
			p.CreatedAt = ca.String
			out = append(out, p)
		}
	}
	return out, nil
}

// GetSyncPolicy fetches a policy by ID.
func (s *Store) GetSyncPolicy(id int64) (*SyncPolicy, error) {
	policies, err := s.ListSyncPolicies()
	if err != nil {
		return nil, err
	}
	for i := range policies {
		if policies[i].ID == id {
			return &policies[i], nil
		}
	}
	return nil, nil
}

// CreateSyncPolicy inserts a sync policy.
func (s *Store) CreateSyncPolicy(p SyncPolicy) (int64, error) {
	if p.IntervalMinutes <= 0 {
		p.IntervalMinutes = 5
	}
	if p.TargetIDs == "" {
		p.TargetIDs = "[]"
	}
	if p.CreatedAt == "" {
		p.CreatedAt = nowStr()
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()

	res, err := db.Exec(`INSERT INTO sync_policies
		(name, enabled, interval_minutes, sync_type, source_type, source_id, source_group, target_type, target_ids, target_group, last_run, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.Name, p.Enabled, p.IntervalMinutes, p.SyncType, p.SourceType, p.SourceID, p.SourceGroup,
		p.TargetType, p.TargetIDs, p.TargetGroup, p.LastRun, p.CreatedAt)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdateSyncPolicy updates an existing sync policy.
func (s *Store) UpdateSyncPolicy(p SyncPolicy) error {
	if p.IntervalMinutes <= 0 {
		p.IntervalMinutes = 5
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`UPDATE sync_policies SET
		name=?, enabled=?, interval_minutes=?, sync_type=?, source_type=?, source_id=?, source_group=?,
		target_type=?, target_ids=?, target_group=? WHERE id=?`,
		p.Name, p.Enabled, p.IntervalMinutes, p.SyncType, p.SourceType, p.SourceID, p.SourceGroup,
		p.TargetType, p.TargetIDs, p.TargetGroup, p.ID)
	return err
}

// UpdatePolicyLastRun marks the policy's last_run timestamp.
func (s *Store) UpdatePolicyLastRun(id int64) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, _ = db.Exec(`UPDATE sync_policies SET last_run=? WHERE id=?`, nowStr(), id)
}

// DeleteSyncPolicy removes a policy by ID.
func (s *Store) DeleteSyncPolicy(id int64) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`DELETE FROM sync_policies WHERE id=?`, id)
	return err
}

// AddSyncLog appends a sync execution log entry.
func (s *Store) AddSyncLog(l SyncLog) {
	if l.Timestamp == "" {
		l.Timestamp = nowStr()
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, _ = db.Exec(`INSERT INTO sync_logs (timestamp, source_node, target_nodes, cookie_count, duration, status, details)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		l.Timestamp, l.SourceNode, l.TargetNodes, l.CookieCount, l.Duration, l.Status, l.Details)
}

// ListSyncLogs returns recent sync logs newest first.
func (s *Store) ListSyncLogs(limit int) ([]SyncLog, error) {
	if limit <= 0 {
		limit = 100
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()

	rows, err := db.Query(`SELECT id, timestamp, source_node, target_nodes, cookie_count, duration, status, details
		FROM sync_logs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]SyncLog, 0)
	for rows.Next() {
		var l SyncLog
		var ts, src, tgts, st, det sql.NullString
		if rows.Scan(&l.ID, &ts, &src, &tgts, &l.CookieCount, &l.Duration, &st, &det) == nil {
			l.Timestamp = ts.String
			l.SourceNode = src.String
			l.TargetNodes = tgts.String
			l.Status = st.String
			l.Details = det.String
			out = append(out, l)
		}
	}
	return out, nil
}

// ClearSyncLogs deletes all sync logs.
func (s *Store) ClearSyncLogs() error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`DELETE FROM sync_logs`)
	return err
}

// ListSSHKeys returns uploaded SSH key metadata rows.
func (s *Store) ListSSHKeys() ([]SSHKey, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()

	rows, err := db.Query(`SELECT id, filename, remark, created_at, size FROM ssh_keys ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SSHKey, 0)
	for rows.Next() {
		var k SSHKey
		var remark, ca sql.NullString
		if rows.Scan(&k.ID, &k.Filename, &remark, &ca, &k.Size) == nil {
			k.Remark = remark.String
			k.CreatedAt = ca.String
			out = append(out, k)
		}
	}
	return out, nil
}

// UpsertSSHKey inserts or updates an SSH key record.
func (s *Store) UpsertSSHKey(filename, remark string, size int64) error {
	if strings.Contains(filename, "/") || strings.Contains(filename, "\\") || strings.Contains(filename, "..") {
		return errors.New("invalid ssh key filename")
	}
	s.mu.RLock()
	db := s.db
	isMySQL := s.dbType == "mysql"
	s.mu.RUnlock()

	if isMySQL {
		_, err := db.Exec(`INSERT INTO ssh_keys (filename, remark, created_at, size) VALUES (?, ?, ?, ?)
			ON DUPLICATE KEY UPDATE remark=VALUES(remark), size=VALUES(size)`, filename, remark, nowStr(), size)
		return err
	}
	_, err := db.Exec(`INSERT INTO ssh_keys (filename, remark, created_at, size) VALUES (?, ?, ?, ?)
		ON CONFLICT(filename) DO UPDATE SET remark=excluded.remark, size=excluded.size`, filename, remark, nowStr(), size)
	return err
}

// UpdateSSHKeyRemark updates remark text for an SSH key.
func (s *Store) UpdateSSHKeyRemark(filename, remark string) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`UPDATE ssh_keys SET remark=? WHERE filename=?`, remark, filename)
	return err
}

// DeleteSSHKey deletes an SSH key record.
func (s *Store) DeleteSSHKey(filename string) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`DELETE FROM ssh_keys WHERE filename=?`, filename)
	return err
}

// GetOAuthIdentity looks up a bound external OIDC identity by (provider, provider_sub).
func (s *Store) GetOAuthIdentity(provider, providerSub string) (*oidcauth.IdentityRecord, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()

	var rec oidcauth.IdentityRecord
	var email, linkedAt sql.NullString
	err := db.QueryRow(`SELECT id, user_id, provider, provider_sub, email, linked_at
		FROM user_oauth_identities WHERE provider = ? AND provider_sub = ? LIMIT 1`,
		strings.TrimSpace(provider), strings.TrimSpace(providerSub)).
		Scan(&rec.ID, &rec.UserID, &rec.Provider, &rec.ProviderSub, &email, &linkedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec.Email = email.String
	rec.LinkedAt = linkedAt.String
	return &rec, nil
}

// ListOAuthIdentities returns all linked OIDC identities on the single-user Hub.
func (s *Store) ListOAuthIdentities() ([]oidcauth.IdentityRecord, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()

	rows, err := db.Query(`SELECT id, user_id, provider, provider_sub, email, linked_at FROM user_oauth_identities ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]oidcauth.IdentityRecord, 0)
	for rows.Next() {
		var rec oidcauth.IdentityRecord
		var email, linkedAt sql.NullString
		if rows.Scan(&rec.ID, &rec.UserID, &rec.Provider, &rec.ProviderSub, &email, &linkedAt) == nil {
			rec.Email = email.String
			rec.LinkedAt = linkedAt.String
			out = append(out, rec)
		}
	}
	return out, nil
}

// LinkOAuthIdentity binds an external OIDC identity to the local admin account (user_id=1).
func (s *Store) LinkOAuthIdentity(userID int64, provider, providerSub, email string) error {
	if userID <= 0 {
		userID = 1
	}
	s.mu.RLock()
	db := s.db
	isMySQL := s.dbType == "mysql"
	s.mu.RUnlock()

	ts := nowStr()
	if isMySQL {
		_, err := db.Exec(`INSERT INTO user_oauth_identities (user_id, provider, provider_sub, email, linked_at)
			VALUES (?, ?, ?, ?, ?) ON DUPLICATE KEY UPDATE user_id=VALUES(user_id), email=VALUES(email), linked_at=VALUES(linked_at)`,
			userID, strings.TrimSpace(provider), strings.TrimSpace(providerSub), strings.ToLower(strings.TrimSpace(email)), ts)
		return err
	}
	_, err := db.Exec(`INSERT OR REPLACE INTO user_oauth_identities (user_id, provider, provider_sub, email, linked_at)
		VALUES (?, ?, ?, ?, ?)`,
		userID, strings.TrimSpace(provider), strings.TrimSpace(providerSub), strings.ToLower(strings.TrimSpace(email)), ts)
	return err
}

// UnlinkOAuthIdentity removes a linked OIDC identity by (provider, provider_sub).
func (s *Store) UnlinkOAuthIdentity(provider, providerSub string) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`DELETE FROM user_oauth_identities WHERE provider = ? AND provider_sub = ?`,
		strings.TrimSpace(provider), strings.TrimSpace(providerSub))
	return err
}

// HasLocalPassword returns true if the admin password hash is configured.
func (s *Store) HasLocalPassword() bool {
	return strings.TrimSpace(s.GetSettingDefault("admin_password_hash", "")) != ""
}

