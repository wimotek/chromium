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
	"github.com/wimotek/chromium-sync-saas/internal/config"
	"github.com/wimotek/hubcore/pkg/chromiumsync"
	"github.com/wimotek/hubcore/pkg/edgeagent"
	"github.com/wimotek/hubcore/pkg/oidcauth"
	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

// Store encapsulates SQLite WAL and MySQL persistence for the multi-tenant SaaS Hub.
type Store struct {
	mu            sync.RWMutex
	txMu          sync.Mutex
	db            *sql.DB
	dbType        string
	dbTarget      string
	backupDir     string
	backupRunMu   sync.Mutex
	backupStateMu sync.Mutex
	backupRunning bool
	backupStopCh  chan struct{}
	lastBackupAt  string
	lastBackupOk  bool
	lastBackupErr string
}

// Open initializes the database connection, applies all 13 tables, and seeds plans/levels/settings.
func Open(cfg *config.Config) (*Store, error) {
	s := &Store{}
	if err := s.Connect(cfg.Bootstrap, cfg); err != nil {
		return nil, err
	}
	return s, nil
}

// TestDBConnection validates connectivity to a candidate SQLite/MySQL configuration.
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
	if strings.EqualFold(strings.TrimSpace(b.DBType), "mysql") {
		port := b.MySQLPort
		if port <= 0 {
			port = 3306
		}
		dsn := fmt.Sprintf("%s:%s@tcp(%s:%d)/%s?charset=utf8mb4&parseTime=false&timeout=5s&readTimeout=15s&writeTimeout=15s&loc=Local",
			b.MySQLUser, b.MySQLPassword, b.MySQLHost, port, b.MySQLDatabase)
		db, err := sql.Open("mysql", dsn)
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(32)
		db.SetMaxIdleConns(10)
		db.SetConnMaxIdleTime(2 * time.Minute)
		db.SetConnMaxLifetime(5 * time.Minute)
		return db, nil
	}

	path := b.SQLitePath
	if path == "" {
		path = "/data/saas.db"
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(15000)&_pragma=foreign_keys(ON)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-16000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetConnMaxLifetime(0)
	return db, nil
}

// Connect opens or switches the active database handle and runs migrations + seeding.
func (s *Store) Connect(b config.BootstrapConfig, cfg *config.Config) error {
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
	dbType := "sqlite"
	target := b.SQLitePath
	if target == "" {
		target = "/data/saas.db"
	}
	if strings.EqualFold(strings.TrimSpace(b.DBType), "mysql") {
		dbType = "mysql"
		port := b.MySQLPort
		if port <= 0 {
			port = 3306
		}
		target = fmt.Sprintf("mysql://%s:%d/%s", b.MySQLHost, port, b.MySQLDatabase)
	}
	backupDir := filepath.Join("/data", "backups")
	if cfg != nil && cfg.DataDir != "" {
		backupDir = filepath.Join(cfg.DataDir, "backups")
	}

	s.mu.Lock()
	if s.db != nil {
		_ = s.db.Close()
	}
	s.db = db
	s.dbType = dbType
	s.dbTarget = target
	s.backupDir = backupDir
	s.mu.Unlock()

	if err := s.migrate(); err != nil {
		return err
	}
	return s.seedDefaults(cfg)
}

func (s *Store) DBType() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.dbType
}

func (s *Store) Close() {
	s.StopBackupLoop()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		_ = s.db.Close()
		s.db = nil
	}
}

func (s *Store) quoteIdent(name string) string {
	if s.dbType == "mysql" {
		return "`" + name + "`"
	}
	return `"` + name + `"`
}

func nowStr() string {
	return time.Now().Format("2006-01-02 15:04:05")
}

func (s *Store) migrate() error {
	s.mu.RLock()
	db := s.db
	isMySQL := s.dbType == "mysql"
	s.mu.RUnlock()

	pk := "INTEGER PRIMARY KEY AUTOINCREMENT"
	keyCol := "TEXT PRIMARY KEY"
	if isMySQL {
		pk = "BIGINT PRIMARY KEY AUTO_INCREMENT"
		keyCol = "VARCHAR(128) PRIMARY KEY"
	}

	stmts := []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS plans (
			id %s, code VARCHAR(64) UNIQUE NOT NULL, name VARCHAR(128) NOT NULL,
			monthly_price_units BIGINT DEFAULT 0, max_nodes INTEGER DEFAULT 3,
			max_active_leases INTEGER DEFAULT 2, max_monthly_traffic_bytes BIGINT DEFAULT 10737418240,
			platform_fee_discount_bps INTEGER DEFAULT 0, can_share_nodes INTEGER DEFAULT 1,
			is_default INTEGER DEFAULT 0, description VARCHAR(255) DEFAULT ''
		)`, pk),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS user_levels (
			id %s, code VARCHAR(32) UNIQUE NOT NULL, name VARCHAR(64) NOT NULL,
			rank_order INTEGER DEFAULT 1, badge_color VARCHAR(32) DEFAULT '#94a3b8',
			min_online_hours INTEGER DEFAULT 0, min_contributed_gb INTEGER DEFAULT 0,
			max_avg_latency_ms INTEGER DEFAULT 0, min_speed_kbps INTEGER DEFAULT 0,
			reverse_fee_bps INTEGER DEFAULT 2500, public_wss_fee_bps INTEGER DEFAULT 1000,
			buyer_discount_bps INTEGER DEFAULT 0, description VARCHAR(255) DEFAULT ''
		)`, pk),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS users (
			id %s, username VARCHAR(64) UNIQUE NOT NULL, email VARCHAR(191) UNIQUE,
			email_verified INTEGER DEFAULT 0, password_hash VARCHAR(255) NOT NULL,
			role VARCHAR(32) DEFAULT 'user', status VARCHAR(32) DEFAULT 'active',
			plan_id BIGINT DEFAULT 1, invite_code VARCHAR(32) UNIQUE, invited_by_id BIGINT DEFAULT 0,
			level_id BIGINT DEFAULT 1, level_locked INTEGER DEFAULT 0,
			total_online_seconds BIGINT DEFAULT 0, avg_node_latency_ms INTEGER DEFAULT 0,
			avg_node_speed_kbps INTEGER DEFAULT 0, contributed_traffic_bytes BIGINT DEFAULT 0,
			level_score INTEGER DEFAULT 0, level_evaluated_at VARCHAR(64) DEFAULT '',
			last_level_change_reason VARCHAR(255) DEFAULT '',
			balance_units BIGINT DEFAULT 0, frozen_units BIGINT DEFAULT 0,
			total_recharged_units BIGINT DEFAULT 0, total_spent_units BIGINT DEFAULT 0,
			total_earned_units BIGINT DEFAULT 0, monthly_traffic_bytes BIGINT DEFAULT 0,
			self_reverse_billed_bytes BIGINT DEFAULT 0, self_reverse_billed_units BIGINT DEFAULT 0,
			last_checkin_date VARCHAR(16) DEFAULT '', checkin_streak INTEGER DEFAULT 0,
			last_monthly_claim_ym VARCHAR(16) DEFAULT '',
			api_key VARCHAR(128) UNIQUE NOT NULL, cluster_join_token VARCHAR(128) UNIQUE NOT NULL,
			created_at VARCHAR(64) DEFAULT '', last_login_at VARCHAR(64) DEFAULT ''
		)`, pk),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS referral_rewards (
			id %s, inviter_id BIGINT NOT NULL, invitee_id BIGINT NOT NULL,
			invitee_username VARCHAR(64) NOT NULL, inviter_bonus_units BIGINT DEFAULT 0,
			invitee_bonus_units BIGINT DEFAULT 0, status VARCHAR(32) DEFAULT 'credited',
			remark VARCHAR(255) DEFAULT '', created_at VARCHAR(64) NOT NULL
		)`, pk),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS announcements (
			id %s, title VARCHAR(200) NOT NULL, content TEXT NOT NULL,
			level VARCHAR(32) DEFAULT 'info', is_pinned INTEGER DEFAULT 0,
			is_active INTEGER DEFAULT 1, show_on_auth INTEGER DEFAULT 1,
			author_username VARCHAR(64) DEFAULT 'admin',
			created_at VARCHAR(64) NOT NULL, updated_at VARCHAR(64) NOT NULL
		)`, pk),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS nodes (
			id %s, owner_id BIGINT NOT NULL, name VARCHAR(255) NOT NULL,
			group_name VARCHAR(128) DEFAULT '默认分组', enabled INTEGER DEFAULT 1,
			conn_type VARCHAR(32) DEFAULT 'reverse', node_uuid VARCHAR(128) DEFAULT '',
			fingerprint VARCHAR(128) DEFAULT '', is_source INTEGER DEFAULT 0,
			remote_cdp_port INTEGER DEFAULT 9222, local_bind_port INTEGER DEFAULT 0,
			cookie_count INTEGER DEFAULT 0, auto_tunnel INTEGER DEFAULT 1,
			status VARCHAR(64) DEFAULT 'stopped', last_sync VARCHAR(64) DEFAULT '',
			network_mode VARCHAR(64) DEFAULT '', recommended_endpoint VARCHAR(255) DEFAULT '',
			wss_endpoint VARCHAR(255) DEFAULT '', edge_wss_secret VARCHAR(255) DEFAULT '',
			last_ip VARCHAR(64) DEFAULT '', ipv4_reachable INTEGER DEFAULT 0, ipv6_reachable INTEGER DEFAULT 0,
			client_type VARCHAR(32) DEFAULT 'desktop', api_enabled INTEGER DEFAULT 1,
			cdp_rx_bytes BIGINT DEFAULT 0, cdp_tx_bytes BIGINT DEFAULT 0,
			net_rx_bytes BIGINT DEFAULT 0, net_tx_bytes BIGINT DEFAULT 0,
			active_cdp_streams INTEGER DEFAULT 0, last_metrics_at VARCHAR(64) DEFAULT '',
			avg_latency_ms INTEGER DEFAULT 0, avg_speed_kbps INTEGER DEFAULT 0,
			online_seconds BIGINT DEFAULT 0, last_online_tick_at VARCHAR(64) DEFAULT '',
			share_enabled INTEGER DEFAULT 0, share_title VARCHAR(255) DEFAULT '',
			share_region VARCHAR(64) DEFAULT 'Global', share_tags VARCHAR(255) DEFAULT '',
			seller_price_per_hour_units BIGINT DEFAULT 5000, seller_price_per_gb_units BIGINT DEFAULT 10000,
			max_concurrent_leases INTEGER DEFAULT 1, active_lease_count INTEGER DEFAULT 0,
			isolation_mode VARCHAR(32) DEFAULT 'exclusive_slot',
			total_leased_seconds BIGINT DEFAULT 0, total_leased_bytes BIGINT DEFAULT 0,
			created_at VARCHAR(64) DEFAULT ''
		)`, pk),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS node_leases (
			id %s, node_id BIGINT NOT NULL, seller_id BIGINT NOT NULL, buyer_id BIGINT NOT NULL,
			status VARCHAR(32) DEFAULT 'active', lease_token VARCHAR(64) UNIQUE NOT NULL,
			isolation_profile_id VARCHAR(64) NOT NULL, channel_type VARCHAR(32) DEFAULT 'reverse',
			seller_level_code VARCHAR(32) DEFAULT 'lv1',
			seller_hour_units BIGINT DEFAULT 0, buyer_hour_units BIGINT DEFAULT 0,
			seller_gb_units BIGINT DEFAULT 0, buyer_gb_units BIGINT DEFAULT 0,
			platform_fee_bps INTEGER DEFAULT 2000, consumed_bytes BIGINT DEFAULT 0,
			billed_bytes BIGINT DEFAULT 0, billed_seconds BIGINT DEFAULT 0,
			buyer_spent_units BIGINT DEFAULT 0, seller_earned_units BIGINT DEFAULT 0,
			platform_profit_units BIGINT DEFAULT 0, started_at VARCHAR(64) NOT NULL,
			last_billed_at VARCHAR(64) NOT NULL, ended_at VARCHAR(64) DEFAULT '',
			end_reason VARCHAR(128) DEFAULT ''
		)`, pk),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS billing_ledger (
			id %s, user_id BIGINT NOT NULL, related_lease_id BIGINT DEFAULT 0,
			related_node_id BIGINT DEFAULT 0, tx_type VARCHAR(32) NOT NULL,
			amount_units BIGINT DEFAULT 0, balance_after_units BIGINT DEFAULT 0,
			platform_spread_units BIGINT DEFAULT 0, remark VARCHAR(255) DEFAULT '',
			created_at VARCHAR(64) NOT NULL
		)`, pk),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS sync_policies (
			id %s, owner_id BIGINT NOT NULL, name VARCHAR(255) NOT NULL,
			enabled INTEGER DEFAULT 1, interval_minutes INTEGER DEFAULT 15,
			sync_type VARCHAR(64) DEFAULT 'smart_merge', source_type VARCHAR(32) DEFAULT 'all',
			source_id BIGINT DEFAULT 0, source_group VARCHAR(128) DEFAULT '',
			target_type VARCHAR(32) DEFAULT 'all', target_ids TEXT,
			target_group VARCHAR(128) DEFAULT '', created_at VARCHAR(64) DEFAULT '',
			last_run VARCHAR(64) DEFAULT ''
		)`, pk),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS sync_logs (
			id %s, owner_id BIGINT NOT NULL, timestamp VARCHAR(64) NOT NULL,
			source_node VARCHAR(255) DEFAULT '', target_nodes VARCHAR(255) DEFAULT '',
			cookie_count INTEGER DEFAULT 0, duration VARCHAR(32) DEFAULT '',
			status VARCHAR(32) NOT NULL, details TEXT
		)`, pk),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS recharge_orders (
			id %s, order_no VARCHAR(64) UNIQUE NOT NULL, user_id BIGINT NOT NULL,
			channel VARCHAR(32) DEFAULT 'alipay', amount_units BIGINT DEFAULT 0,
			status VARCHAR(32) DEFAULT 'pending', pay_url TEXT, qr_code_text TEXT,
			external_trade_no VARCHAR(128) DEFAULT '', created_at VARCHAR(64) NOT NULL,
			paid_at VARCHAR(64) DEFAULT '', remark VARCHAR(255) DEFAULT ''
		)`, pk),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS traffic_stats (
			id %s, owner_id BIGINT NOT NULL, node_id BIGINT NOT NULL,
			lease_id BIGINT DEFAULT 0, bucket_hour VARCHAR(32) NOT NULL,
			channel_type VARCHAR(32) NOT NULL, rx_bytes BIGINT DEFAULT 0,
			tx_bytes BIGINT DEFAULT 0, request_count BIGINT DEFAULT 0,
			duration_sec BIGINT DEFAULT 0,
			UNIQUE(node_id, lease_id, bucket_hour, channel_type)
		)`, pk),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS audit_logs (
			id %s, actor_id BIGINT DEFAULT 0, actor_username VARCHAR(64) DEFAULT 'anonymous',
			action VARCHAR(64) NOT NULL, target_type VARCHAR(64) DEFAULT '',
			target_id VARCHAR(128) DEFAULT '', ip VARCHAR(64) DEFAULT 'unknown',
			status VARCHAR(32) DEFAULT 'ok', detail_json TEXT,
			created_at VARCHAR(64) NOT NULL
		)`, pk),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS user_oauth_identities (
			id %s,
			user_id BIGINT NOT NULL,
			provider VARCHAR(64) NOT NULL,
			provider_sub VARCHAR(191) NOT NULL,
			email VARCHAR(255) DEFAULT '',
			linked_at VARCHAR(64) NOT NULL,
			UNIQUE(provider, provider_sub)
		)`, pk),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS settings (%s %s, value TEXT NOT NULL)`, s.quoteIdent("key"), keyCol),
	}

	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("saas migrate failed: %w", err)
		}
	}

	indexes := []struct {
		name string
		body string
	}{
		{"idx_nodes_owner_id", "ON nodes (owner_id)"},
		{"idx_nodes_owner_uuid", "ON nodes (owner_id, node_uuid)"},
		{"idx_nodes_market", "ON nodes (enabled, share_enabled, api_enabled)"},
		{"idx_node_leases_buyer_status", "ON node_leases (buyer_id, status)"},
		{"idx_node_leases_seller_status", "ON node_leases (seller_id, status)"},
		{"idx_node_leases_node_status", "ON node_leases (node_id, status)"},
		{"idx_audit_logs_actor_id", "ON audit_logs (actor_id, id)"},
		{"idx_billing_ledger_user_id", "ON billing_ledger (user_id, id)"},
	}
	for _, idx := range indexes {
		var idxSQL string
		if isMySQL {
			idxSQL = fmt.Sprintf("CREATE INDEX %s %s", idx.name, idx.body)
		} else {
			idxSQL = fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s %s", idx.name, idx.body)
		}
		if _, err := db.Exec(idxSQL); err != nil {
			low := strings.ToLower(err.Error())
			if isMySQL && (strings.Contains(low, "duplicate key name") || strings.Contains(low, "1061")) {
				continue
			}
			return fmt.Errorf("saas index migrate (%s) failed: %w", idx.name, err)
		}
	}
	return nil
}

func (s *Store) highestLevelID(db *sql.DB) int64 {
	var id int64
	if err := db.QueryRow(`SELECT id FROM user_levels ORDER BY rank_order DESC, id DESC LIMIT 1`).Scan(&id); err == nil && id > 0 {
		return id
	}
	return 1
}

func (s *Store) lowestLevelID(db *sql.DB) int64 {
	var id int64
	if err := db.QueryRow(`SELECT id FROM user_levels ORDER BY rank_order ASC, id ASC LIMIT 1`).Scan(&id); err == nil && id > 0 {
		return id
	}
	return 1
}

func (s *Store) seedDefaults(cfg *config.Config) error {
	// Seed Plans
	if plans, err := s.ListPlans(); err == nil && len(plans) == 0 {
		defaults := []Plan{
			{Code: "free", Name: "免费体验版", MonthlyPriceUnits: 0, MaxNodes: 5, MaxActiveLeases: 3, MaxMonthlyTrafficBytes: 20 * 1024 * 1024 * 1024, PlatformFeeDiscountBps: 0, CanShareNodes: true, IsDefault: true, Description: "适合个人开发与轻量节点共享"},
			{Code: "pro", Name: "专业集群版", MonthlyPriceUnits: 290000, MaxNodes: 30, MaxActiveLeases: 15, MaxMonthlyTrafficBytes: 200 * 1024 * 1024 * 1024, PlatformFeeDiscountBps: 500, CanShareNodes: true, IsDefault: false, Description: "高频并发 CDP 与多节点自动调度"},
			{Code: "enterprise", Name: "企业旗舰版", MonthlyPriceUnits: 990000, MaxNodes: 200, MaxActiveLeases: 100, MaxMonthlyTrafficBytes: 2 * 1024 * 1024 * 1024 * 1024, PlatformFeeDiscountBps: 1000, CanShareNodes: true, IsDefault: false, Description: "大并发分布式采集与专属费率折扣"},
		}
		for _, p := range defaults {
			_, _ = s.db.Exec(`INSERT INTO plans (code, name, monthly_price_units, max_nodes, max_active_leases, max_monthly_traffic_bytes, platform_fee_discount_bps, can_share_nodes, is_default, description)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				p.Code, p.Name, p.MonthlyPriceUnits, p.MaxNodes, p.MaxActiveLeases, p.MaxMonthlyTrafficBytes, p.PlatformFeeDiscountBps, boolInt(p.CanShareNodes), boolInt(p.IsDefault), p.Description)
		}
	}

	// Seed User Levels (LV1 - LV5)
	if levels, err := s.ListUserLevels(); err == nil && len(levels) == 0 {
		defaults := []UserLevel{
			{Code: "lv1", Name: "LV1 新秀节点主", RankOrder: 1, BadgeColor: "#94a3b8", MinOnlineHours: 0, MinContributedGB: 0, ReverseFeeBps: 2500, PublicWSSFeeBps: 1200, BuyerDiscountBps: 0, Description: "默认等级"},
			{Code: "lv2", Name: "LV2 稳定贡献者", RankOrder: 2, BadgeColor: "#38bdf8", MinOnlineHours: 24, MinContributedGB: 5, ReverseFeeBps: 2000, PublicWSSFeeBps: 1000, BuyerDiscountBps: 200, Description: "在线满 24 小时且贡献 5GB"},
			{Code: "lv3", Name: "LV3 优质节点主", RankOrder: 3, BadgeColor: "#10b981", MinOnlineHours: 120, MinContributedGB: 30, ReverseFeeBps: 1500, PublicWSSFeeBps: 800, BuyerDiscountBps: 400, Description: "高可用节点主，平台抽成大幅降低"},
			{Code: "lv4", Name: "LV4 核心伙伴", RankOrder: 4, BadgeColor: "#f59e0b", MinOnlineHours: 480, MinContributedGB: 150, ReverseFeeBps: 1200, PublicWSSFeeBps: 600, BuyerDiscountBps: 600, Description: "长期核心节点主"},
			{Code: "lv5", Name: "LV5 传奇节点主", RankOrder: 5, BadgeColor: "#a855f7", MinOnlineHours: 1440, MinContributedGB: 500, ReverseFeeBps: 800, PublicWSSFeeBps: 400, BuyerDiscountBps: 1000, Description: "顶级节点主，享最低通道差价"},
		}
		for _, lv := range defaults {
			_, _ = s.db.Exec(`INSERT INTO user_levels (code, name, rank_order, badge_color, min_online_hours, min_contributed_gb, max_avg_latency_ms, min_speed_kbps, reverse_fee_bps, public_wss_fee_bps, buyer_discount_bps, description)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				lv.Code, lv.Name, lv.RankOrder, lv.BadgeColor, lv.MinOnlineHours, lv.MinContributedGB, lv.MaxAvgLatencyMs, lv.MinSpeedKbps, lv.ReverseFeeBps, lv.PublicWSSFeeBps, lv.BuyerDiscountBps, lv.Description)
		}
	}

	// Seed Settings
	defFee := "2000"
	defBonus := "50000"
	defPubReg := "1"
	defSelfRech := "1"
	if cfg != nil {
		defFee = strconv.Itoa(cfg.DefaultFeeBps)
		defBonus = strconv.FormatInt(cfg.WelcomeBonusUnits, 10)
		if !cfg.AllowPublicRegister {
			defPubReg = "0"
		}
		if !cfg.AllowSelfRecharge {
			defSelfRech = "0"
		}
	}
	defaults := map[string]string{
		"allow_public_register":           defPubReg,
		"require_email_verify":            "0",
		"allow_self_recharge":             defSelfRech,
		"platform_fee_bps":                defFee,
		"welcome_bonus_units":             defBonus,
		"market_base_hour_units":          "5000",
		"market_base_gb_units":            "10000",
		"self_reverse_price_per_gb_units": "2000",
		"referral_enabled":                "1",
		"referral_inviter_bonus_units":    "20000",
		"referral_invitee_bonus_units":    "10000",
		"promo_monthly_claim_enabled":     "1",
		"promo_monthly_claim_units":       "30000",
		"promo_daily_checkin_enabled":     "1",
		"promo_daily_checkin_units":       "2000",
		"alipay_enabled":                  "1",
		"wechat_enabled":                  "1",
		"payment_sandbox_enabled":         "1",
		"payment_webhook_secret":          edgeagent.GeneratePrefixedToken("wmtk_pay_", 16),
		"cookie_domain_mode":              "all",
		"cookie_domain_list":              "[]",
		"cookie_cleanup_enabled":          "0",
		"cookie_cleanup_days":             "30",
		"cookie_cleanup_domains":          "[]",
		"cookie_cleanup_keywords":         "[]",
		"cookie_cleanup_session":          "0",
		"oauth_issuer":                    "",
		"oauth_client_id":                 "",
		"oauth_client_secret":             "",
		"oauth_redirect_uri":              "",
		"allow_new_user_registration":     "1",
		"router_default_strategy":         "health_first",
		"router_failure_threshold":        "3",
		"router_open_cooldown_sec":        "30",
		"router_probe_timeout_sec":        "3",
		"router_sticky_ttl_min":           "30",
		"router_enable_pre_probe":         "1",
		"router_enable_circuit":           "1",
		"router_enable_stickiness":        "1",
		"db_backup_enabled":               "1",
		"db_backup_interval_hours":        "6",
		"db_backup_retain_days":           "7",
		"db_backup_max_files":             "28",
	}
	for k, v := range defaults {
		if _, ok := s.GetSetting(k); !ok {
			_ = s.SetSetting(k, v)
		}
	}
	// Ensure existing admin accounts stuck at the default lowest unlocked level are promoted to the highest level.
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	if db != nil {
		highID := s.highestLevelID(db)
		lowID := s.lowestLevelID(db)
		if highID > lowID {
			_, _ = db.Exec(`UPDATE users SET level_id = ?, level_locked = 1, last_level_change_reason = ? WHERE role = 'admin' AND level_locked = 0 AND level_id = ?`,
				highID, "平台管理员默认最高等级", lowID)
		}
	}
	return nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// --- Settings ---

func (s *Store) GetSetting(key string) (string, bool) {
	s.mu.RLock()
	db := s.db
	kCol := s.quoteIdent("key")
	s.mu.RUnlock()
	var val sql.NullString
	if err := db.QueryRow(fmt.Sprintf(`SELECT value FROM settings WHERE %s = ?`, kCol), key).Scan(&val); err != nil {
		return "", false
	}
	return val.String, true
}

func (s *Store) GetSettingDefault(key, def string) string {
	if v, ok := s.GetSetting(key); ok {
		return v
	}
	return def
}

func (s *Store) GetSettingInt64(key string, def int64) int64 {
	if v, ok := s.GetSetting(key); ok {
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			return n
		}
	}
	return def
}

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
		var k, v string
		if rows.Scan(&k, &v) == nil {
			out[k] = v
		}
	}
	return out
}

// IsSetupRequired returns true if no admin account exists yet.
func (s *Store) IsSetupRequired(cfg *config.Config) bool {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	var cnt int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE role = 'admin'`).Scan(&cnt); err != nil {
		return true
	}
	return cnt == 0
}

// --- Plans & Levels ---

func (s *Store) ListPlans() ([]Plan, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	rows, err := db.Query(`SELECT id, code, name, monthly_price_units, max_nodes, max_active_leases, max_monthly_traffic_bytes, platform_fee_discount_bps, can_share_nodes, is_default, description FROM plans ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Plan, 0)
	for rows.Next() {
		var p Plan
		var canShare, isDef int
		var desc sql.NullString
		if rows.Scan(&p.ID, &p.Code, &p.Name, &p.MonthlyPriceUnits, &p.MaxNodes, &p.MaxActiveLeases, &p.MaxMonthlyTrafficBytes, &p.PlatformFeeDiscountBps, &canShare, &isDef, &desc) == nil {
			p.MonthlyPriceYuan = UnitsToYuan(p.MonthlyPriceUnits)
			p.CanShareNodes = canShare != 0
			p.IsDefault = isDef != 0
			p.Description = desc.String
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *Store) GetPlan(id int64) (*Plan, error) {
	plans, err := s.ListPlans()
	if err != nil {
		return nil, err
	}
	for i := range plans {
		if plans[i].ID == id {
			return &plans[i], nil
		}
	}
	if len(plans) > 0 {
		return &plans[0], nil
	}
	return nil, errors.New("plan not found")
}

func (s *Store) UpdatePlan(p Plan) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`UPDATE plans SET name=?, monthly_price_units=?, max_nodes=?, max_active_leases=?, max_monthly_traffic_bytes=?, platform_fee_discount_bps=?, can_share_nodes=?, is_default=?, description=? WHERE id=?`,
		p.Name, p.MonthlyPriceUnits, p.MaxNodes, p.MaxActiveLeases, p.MaxMonthlyTrafficBytes, p.PlatformFeeDiscountBps, boolInt(p.CanShareNodes), boolInt(p.IsDefault), p.Description, p.ID)
	return err
}

func (s *Store) ListUserLevels() ([]UserLevel, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	rows, err := db.Query(`SELECT id, code, name, rank_order, badge_color, min_online_hours, min_contributed_gb, max_avg_latency_ms, min_speed_kbps, reverse_fee_bps, public_wss_fee_bps, buyer_discount_bps, description FROM user_levels ORDER BY rank_order ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]UserLevel, 0)
	for rows.Next() {
		var lv UserLevel
		var bc, desc sql.NullString
		if rows.Scan(&lv.ID, &lv.Code, &lv.Name, &lv.RankOrder, &bc, &lv.MinOnlineHours, &lv.MinContributedGB, &lv.MaxAvgLatencyMs, &lv.MinSpeedKbps, &lv.ReverseFeeBps, &lv.PublicWSSFeeBps, &lv.BuyerDiscountBps, &desc) == nil {
			lv.BadgeColor = bc.String
			lv.Description = desc.String
			out = append(out, lv)
		}
	}
	return out, nil
}

func (s *Store) GetUserLevel(id int64) (*UserLevel, error) {
	levels, err := s.ListUserLevels()
	if err != nil {
		return nil, err
	}
	for i := range levels {
		if levels[i].ID == id {
			return &levels[i], nil
		}
	}
	if len(levels) > 0 {
		return &levels[0], nil
	}
	return nil, errors.New("level not found")
}

func (s *Store) UpdateUserLevel(lv UserLevel) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`UPDATE user_levels SET name=?, rank_order=?, badge_color=?, min_online_hours=?, min_contributed_gb=?, max_avg_latency_ms=?, min_speed_kbps=?, reverse_fee_bps=?, public_wss_fee_bps=?, buyer_discount_bps=?, description=? WHERE id=?`,
		lv.Name, lv.RankOrder, lv.BadgeColor, lv.MinOnlineHours, lv.MinContributedGB, lv.MaxAvgLatencyMs, lv.MinSpeedKbps, lv.ReverseFeeBps, lv.PublicWSSFeeBps, lv.BuyerDiscountBps, lv.Description, lv.ID)
	return err
}

// --- Users & Wallet ---

const userCols = `id, username, email, email_verified, password_hash, role, status, plan_id,
	invite_code, invited_by_id, level_id, level_locked, total_online_seconds, avg_node_latency_ms,
	avg_node_speed_kbps, contributed_traffic_bytes, level_score, level_evaluated_at, last_level_change_reason,
	balance_units, frozen_units, total_recharged_units, total_spent_units, total_earned_units,
	monthly_traffic_bytes, self_reverse_billed_bytes, self_reverse_billed_units,
	last_checkin_date, checkin_streak, last_monthly_claim_ym, api_key, cluster_join_token, created_at, last_login_at`

func scanUser(sc interface{ Scan(dest ...any) error }) (*User, error) {
	var u User
	var email, ic, evalAt, reason, lci, lmc, ca, ll sql.NullString
	var ev, llk int
	var invBy sql.NullInt64
	err := sc.Scan(
		&u.ID, &u.Username, &email, &ev, &u.PasswordHash, &u.Role, &u.Status, &u.PlanID,
		&ic, &invBy, &u.LevelID, &llk, &u.TotalOnlineSeconds, &u.AvgNodeLatencyMs,
		&u.AvgNodeSpeedKbps, &u.ContributedTraffic, &u.LevelScore, &evalAt, &reason,
		&u.BalanceUnits, &u.FrozenUnits, &u.TotalRechargedUnits, &u.TotalSpentUnits, &u.TotalEarnedUnits,
		&u.MonthlyTrafficBytes, &u.SelfReverseBilledBytes, &u.SelfReverseBilledUnits,
		&lci, &u.CheckinStreak, &lmc, &u.APIKey, &u.ClusterJoinToken, &ca, &ll,
	)
	if err != nil {
		return nil, err
	}
	u.Email = email.String
	u.EmailVerified = ev != 0
	u.InviteCode = ic.String
	u.InvitedByID = invBy.Int64
	u.LevelLocked = llk != 0
	u.LevelEvaluatedAt = evalAt.String
	u.LastLevelChangeReason = reason.String
	u.LastCheckinDate = lci.String
	u.LastMonthlyClaimYM = lmc.String
	u.CreatedAt = ca.String
	u.LastLoginAt = ll.String
	cp := u.FillComputed(true)
	return &cp, nil
}

func (s *Store) GetUserByID(id int64) (*User, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	u, err := scanUser(db.QueryRow(`SELECT `+userCols+` FROM users WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return u, err
}

func (s *Store) GetUserByUsernameOrEmail(ident string) (*User, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	u, err := scanUser(db.QueryRow(`SELECT `+userCols+` FROM users WHERE username = ? OR email = ? LIMIT 1`, ident, ident))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return u, err
}

func (s *Store) GetUserByAPIKey(key string) (*User, error) {
	if strings.TrimSpace(key) == "" {
		return nil, nil
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	u, err := scanUser(db.QueryRow(`SELECT `+userCols+` FROM users WHERE api_key = ? LIMIT 1`, key))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return u, err
}

func (s *Store) GetUserByJoinToken(tok string) (*User, error) {
	if strings.TrimSpace(tok) == "" {
		return nil, nil
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	u, err := scanUser(db.QueryRow(`SELECT `+userCols+` FROM users WHERE cluster_join_token = ? LIMIT 1`, tok))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return u, err
}

func (s *Store) GetUserByInviteCode(code string) (*User, error) {
	if strings.TrimSpace(code) == "" {
		return nil, nil
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	u, err := scanUser(db.QueryRow(`SELECT `+userCols+` FROM users WHERE invite_code = ? LIMIT 1`, strings.ToUpper(strings.TrimSpace(code))))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return u, err
}

func (s *Store) ListUsers() ([]User, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	rows, err := db.Query(`SELECT ` + userCols + ` FROM users ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]User, 0)
	for rows.Next() {
		if u, err := scanUser(rows); err == nil {
			out = append(out, *u)
		}
	}
	return out, nil
}

// CreateUser hashes password with bcrypt and creates a new tenant user with unique API key & join token.
func (s *Store) CreateUser(username, email, plainPassword, role string, planID int64, invitedByID int64, initialBalance int64) (*User, error) {
	username = strings.TrimSpace(username)
	if username == "" || plainPassword == "" {
		return nil, errors.New("username and password are required")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(plainPassword), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	if role == "" {
		role = "user"
	}
	if planID <= 0 {
		planID = 1
	}
	inviteCode := strings.ToUpper(edgeagent.GeneratePrefixedToken("", 4))
	apiKey := edgeagent.GeneratePrefixedToken("saas_api_", 20)
	joinToken := edgeagent.GeneratePrefixedToken("saas_join_", 20)

	var emailArg any
	if strings.TrimSpace(email) != "" {
		emailArg = strings.ToLower(strings.TrimSpace(email))
	}

	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()

	levelID := s.lowestLevelID(db)
	levelLocked := 0
	levelReason := ""
	if strings.EqualFold(role, "admin") {
		levelID = s.highestLevelID(db)
		levelLocked = 1
		levelReason = "平台管理员默认最高等级"
	}

	res, err := db.Exec(`INSERT INTO users (
		username, email, email_verified, password_hash, role, status, plan_id,
		invite_code, invited_by_id, level_id, level_locked, last_level_change_reason,
		balance_units, api_key, cluster_join_token, created_at
	) VALUES (?, ?, 0, ?, ?, 'active', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		username, emailArg, string(hash), role, planID, inviteCode, invitedByID, levelID, levelLocked, levelReason, initialBalance, apiKey, joinToken, nowStr())
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	if initialBalance > 0 {
		s.AppendLedger(id, 0, 0, "welcome_bonus", initialBalance, initialBalance, 0, "新用户注册体验金")
	}
	return s.GetUserByID(id)
}

func (s *Store) VerifyPassword(u *User, plain string) bool {
	if u == nil || u.PasswordHash == "" {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(plain)) == nil
}

func (s *Store) UpdateUserPassword(userID int64, newPlain string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(newPlain), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err = db.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, string(hash), userID)
	return err
}

func (s *Store) TouchUserLogin(userID int64) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, _ = db.Exec(`UPDATE users SET last_login_at = ? WHERE id = ?`, nowStr(), userID)
}

func (s *Store) RotateUserCredentials(userID int64, rotateAPI, rotateJoin bool) (*User, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	if rotateAPI {
		_, err := db.Exec(`UPDATE users SET api_key = ? WHERE id = ?`, edgeagent.GeneratePrefixedToken("saas_api_", 20), userID)
		if err != nil {
			return nil, err
		}
	}
	if rotateJoin {
		_, err := db.Exec(`UPDATE users SET cluster_join_token = ? WHERE id = ?`, edgeagent.GeneratePrefixedToken("saas_join_", 20), userID)
		if err != nil {
			return nil, err
		}
	}
	return s.GetUserByID(userID)
}

func (s *Store) UpdateUserAdmin(id int64, role, status string, planID, levelID int64, levelLocked bool, emailVerified bool) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`UPDATE users SET role=?, status=?, plan_id=?, level_id=?, level_locked=?, email_verified=? WHERE id=?`,
		role, status, planID, levelID, boolInt(levelLocked), boolInt(emailVerified), id)
	return err
}

func (s *Store) DeleteUser(id int64) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, _ = db.Exec(`DELETE FROM sync_policies WHERE owner_id = ?`, id)
	_, _ = db.Exec(`DELETE FROM nodes WHERE owner_id = ?`, id)
	_, err := db.Exec(`DELETE FROM users WHERE id = ?`, id)
	return err
}

// AdjustUserBalance atomically credits (delta>0) or debits (delta<0) a user wallet and writes a BillingLedger row.
func (s *Store) AdjustUserBalance(userID, deltaUnits int64, txType string, leaseID, nodeID, spreadUnits int64, remark string, allowNegative bool) (int64, error) {
	s.txMu.Lock()
	defer s.txMu.Unlock()

	s.mu.RLock()
	db := s.db
	isMySQL := s.dbType == "mysql"
	s.mu.RUnlock()
	if db == nil {
		return 0, errors.New("database is not open")
	}

	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	var cur int64
	balQuery := `SELECT balance_units FROM users WHERE id = ?`
	if isMySQL {
		balQuery += ` FOR UPDATE`
	}
	if err := tx.QueryRow(balQuery, userID).Scan(&cur); err != nil {
		_ = tx.Rollback()
		return 0, err
	}
	next := cur + deltaUnits
	if !allowNegative && next < 0 {
		_ = tx.Rollback()
		return cur, errors.New("insufficient balance")
	}

	var rechargedAdd, spentAdd, earnedAdd int64
	switch txType {
	case "recharge", "admin_credit", "promo_checkin", "promo_monthly", "referral_bonus", "welcome_bonus":
		if deltaUnits > 0 {
			rechargedAdd = deltaUnits
		}
	case "lease_charge", "plan_subscribe", "self_reverse_charge":
		if deltaUnits < 0 {
			spentAdd = -deltaUnits
		}
	case "lease_earn":
		if deltaUnits > 0 {
			earnedAdd = deltaUnits
		}
	}

	_, err = tx.Exec(`UPDATE users SET
		balance_units = ?,
		total_recharged_units = total_recharged_units + ?,
		total_spent_units = total_spent_units + ?,
		total_earned_units = total_earned_units + ?
		WHERE id = ?`, next, rechargedAdd, spentAdd, earnedAdd, userID)
	if err != nil {
		_ = tx.Rollback()
		return cur, err
	}

	_, err = tx.Exec(`INSERT INTO billing_ledger (user_id, related_lease_id, related_node_id, tx_type, amount_units, balance_after_units, platform_spread_units, remark, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		userID, leaseID, nodeID, txType, deltaUnits, next, spreadUnits, remark, nowStr())
	if err != nil {
		_ = tx.Rollback()
		return cur, err
	}
	return next, tx.Commit()
}

func (s *Store) AppendLedger(userID, leaseID, nodeID int64, txType string, amount, balanceAfter, spread int64, remark string) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, _ = db.Exec(`INSERT INTO billing_ledger (user_id, related_lease_id, related_node_id, tx_type, amount_units, balance_after_units, platform_spread_units, remark, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		userID, leaseID, nodeID, txType, amount, balanceAfter, spread, remark, nowStr())
}

func (s *Store) ListLedger(userID int64, limit int) ([]BillingLedger, error) {
	if limit <= 0 {
		limit = 50
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	rows, err := db.Query(`SELECT id, user_id, related_lease_id, related_node_id, tx_type, amount_units, balance_after_units, platform_spread_units, remark, created_at
		FROM billing_ledger WHERE user_id = ? ORDER BY id DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BillingLedger, 0)
	for rows.Next() {
		var l BillingLedger
		var rmk sql.NullString
		if rows.Scan(&l.ID, &l.UserID, &l.RelatedLeaseID, &l.RelatedNodeID, &l.TxType, &l.AmountUnits, &l.BalanceAfterUnits, &l.PlatformSpreadUnits, &rmk, &l.CreatedAt) == nil {
			l.Remark = rmk.String
			l.AmountYuan = UnitsToYuanStr(l.AmountUnits)
			l.BalanceAfterYuan = UnitsToYuanStr(l.BalanceAfterUnits)
			l.PlatformSpreadYuan = UnitsToYuanStr(l.PlatformSpreadUnits)
			out = append(out, l)
		}
	}
	return out, nil
}

func (s *Store) UpdateUserPromoCheckin(userID int64, dateStr string, streak int) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`UPDATE users SET last_checkin_date=?, checkin_streak=? WHERE id=?`, dateStr, streak, userID)
	return err
}

func (s *Store) UpdateUserMonthlyClaim(userID int64, ym string) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`UPDATE users SET last_monthly_claim_ym=? WHERE id=?`, ym, userID)
	return err
}

func (s *Store) UpdateUserPlan(userID, planID int64) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`UPDATE users SET plan_id=? WHERE id=?`, planID, userID)
	return err
}

func (s *Store) UpdateUserLevelMetrics(userID, levelID int64, onlineAdd, contribAdd int64, score int, reason string) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, _ = db.Exec(`UPDATE users SET level_id=?, total_online_seconds=total_online_seconds+?, contributed_traffic_bytes=contributed_traffic_bytes+?, level_score=?, level_evaluated_at=?, last_level_change_reason=? WHERE id=?`,
		levelID, onlineAdd, contribAdd, score, nowStr(), reason, userID)
}

// --- Referrals ---

func (s *Store) CreateReferralReward(inviterID, inviteeID int64, inviteeUsername string, inviterBonus, inviteeBonus int64, remark string) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, _ = db.Exec(`INSERT INTO referral_rewards (inviter_id, invitee_id, invitee_username, inviter_bonus_units, invitee_bonus_units, status, remark, created_at)
		VALUES (?, ?, ?, ?, ?, 'credited', ?, ?)`, inviterID, inviteeID, inviteeUsername, inviterBonus, inviteeBonus, remark, nowStr())
}

func (s *Store) ListReferralRewards(inviterID int64, limit int) ([]ReferralReward, error) {
	if limit <= 0 {
		limit = 100
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	var (
		rows *sql.Rows
		err  error
	)
	if inviterID > 0 {
		rows, err = db.Query(`SELECT id, inviter_id, invitee_id, invitee_username, inviter_bonus_units, invitee_bonus_units, status, remark, created_at FROM referral_rewards WHERE inviter_id=? ORDER BY id DESC LIMIT ?`, inviterID, limit)
	} else {
		rows, err = db.Query(`SELECT id, inviter_id, invitee_id, invitee_username, inviter_bonus_units, invitee_bonus_units, status, remark, created_at FROM referral_rewards ORDER BY id DESC LIMIT ?`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ReferralReward, 0)
	for rows.Next() {
		var r ReferralReward
		var rmk sql.NullString
		if rows.Scan(&r.ID, &r.InviterID, &r.InviteeID, &r.InviteeUsername, &r.InviterBonusUnits, &r.InviteeBonusUnits, &r.Status, &rmk, &r.CreatedAt) == nil {
			r.Remark = rmk.String
			r.InviterBonusYuan = UnitsToYuanStr(r.InviterBonusUnits)
			r.InviteeBonusYuan = UnitsToYuanStr(r.InviteeBonusUnits)
			out = append(out, r)
		}
	}
	return out, nil
}

// --- Announcements ---

func (s *Store) ListAnnouncements(onlyActive, onlyAuth bool) ([]Announcement, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	query := `SELECT id, title, content, level, is_pinned, is_active, show_on_auth, author_username, created_at, updated_at FROM announcements`
	var conds []string
	if onlyActive {
		conds = append(conds, "is_active = 1")
	}
	if onlyAuth {
		conds = append(conds, "show_on_auth = 1")
	}
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += " ORDER BY is_pinned DESC, id DESC"
	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Announcement, 0)
	for rows.Next() {
		var a Announcement
		var pin, act, soa int
		var author sql.NullString
		if rows.Scan(&a.ID, &a.Title, &a.Content, &a.Level, &pin, &act, &soa, &author, &a.CreatedAt, &a.UpdatedAt) == nil {
			a.IsPinned = pin != 0
			a.IsActive = act != 0
			a.ShowOnAuth = soa != 0
			a.AuthorUsername = author.String
			out = append(out, a)
		}
	}
	return out, nil
}

func (s *Store) CreateAnnouncement(a Announcement) (int64, error) {
	if a.Level == "" {
		a.Level = "info"
	}
	ts := nowStr()
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	res, err := db.Exec(`INSERT INTO announcements (title, content, level, is_pinned, is_active, show_on_auth, author_username, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.Title, a.Content, a.Level, boolInt(a.IsPinned), boolInt(a.IsActive), boolInt(a.ShowOnAuth), a.AuthorUsername, ts, ts)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) UpdateAnnouncement(a Announcement) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`UPDATE announcements SET title=?, content=?, level=?, is_pinned=?, is_active=?, show_on_auth=?, updated_at=? WHERE id=?`,
		a.Title, a.Content, a.Level, boolInt(a.IsPinned), boolInt(a.IsActive), boolInt(a.ShowOnAuth), nowStr(), a.ID)
	return err
}

func (s *Store) DeleteAnnouncement(id int64) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`DELETE FROM announcements WHERE id=?`, id)
	return err
}

// --- Nodes ---

const saasNodeCols = `id, owner_id, name, group_name, enabled, conn_type, node_uuid, fingerprint,
	is_source, remote_cdp_port, local_bind_port, cookie_count, auto_tunnel, status, last_sync,
	network_mode, recommended_endpoint, wss_endpoint, edge_wss_secret, last_ip, ipv4_reachable, ipv6_reachable,
	client_type, api_enabled, cdp_rx_bytes, cdp_tx_bytes, net_rx_bytes, net_tx_bytes, active_cdp_streams,
	last_metrics_at, avg_latency_ms, avg_speed_kbps, online_seconds, last_online_tick_at,
	share_enabled, share_title, share_region, share_tags, seller_price_per_hour_units, seller_price_per_gb_units,
	max_concurrent_leases, active_lease_count, isolation_mode, total_leased_seconds, total_leased_bytes, created_at`

func scanSaaSNode(sc interface{ Scan(dest ...any) error }) (*Node, error) {
	var n Node
	var grp, ct, uuid, fp, st, ls, nm, rec, wss, sec, lip, ctype, lma, lot, stitle, sreg, stags, iso, ca sql.NullString
	err := sc.Scan(
		&n.ID, &n.OwnerID, &n.Name, &grp, &n.Enabled, &ct, &uuid, &fp,
		&n.IsSource, &n.RemoteCDPPort, &n.LocalBindPort, &n.CookieCount, &n.AutoTunnel, &st, &ls,
		&nm, &rec, &wss, &sec, &lip, &n.IPv4Reachable, &n.IPv6Reachable,
		&ctype, &n.APIEnabled, &n.CDPRxBytes, &n.CDPTxBytes, &n.NetRxBytes, &n.NetTxBytes, &n.ActiveCDPStreams,
		&lma, &n.AvgLatencyMs, &n.AvgSpeedKbps, &n.OnlineSeconds, &lot,
		&n.ShareEnabled, &stitle, &sreg, &stags, &n.SellerPricePerHour, &n.SellerPricePerGB,
		&n.MaxConcurrentLeases, &n.ActiveLeaseCount, &iso, &n.TotalLeasedSeconds, &n.TotalLeasedBytes, &ca,
	)
	if err != nil {
		return nil, err
	}
	n.GroupName = grp.String
	if n.GroupName == "" {
		n.GroupName = "默认分组"
	}
	n.ConnType = ct.String
	n.NodeUUID = uuid.String
	n.Fingerprint = fp.String
	n.Status = st.String
	n.LastSync = ls.String
	n.NetworkMode = nm.String
	n.RecommendedEndpoint = rec.String
	n.WSSEndpoint = wss.String
	n.EdgeWSSSecret = sec.String
	n.LastIP = lip.String
	n.ClientType = ctype.String
	n.LastMetricsAt = lma.String
	n.LastOnlineTickAt = lot.String
	n.ShareTitle = stitle.String
	n.ShareRegion = sreg.String
	if n.ShareRegion == "" {
		n.ShareRegion = "Global"
	}
	n.ShareTags = stags.String
	n.IsolationMode = iso.String
	n.CreatedAt = ca.String
	if strings.EqualFold(n.ClientType, "android") {
		n.APIEnabled = 0
		n.ShareEnabled = 0
	}
	return &n, nil
}

func (s *Store) ListNodes(ownerID int64) ([]Node, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	var (
		rows *sql.Rows
		err  error
	)
	if ownerID > 0 {
		rows, err = db.Query(`SELECT `+saasNodeCols+` FROM nodes WHERE owner_id = ? ORDER BY id ASC`, ownerID)
	} else {
		rows, err = db.Query(`SELECT ` + saasNodeCols + ` FROM nodes ORDER BY id ASC`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Node, 0)
	for rows.Next() {
		if n, err := scanSaaSNode(rows); err == nil {
			out = append(out, *n)
		}
	}
	return out, nil
}

func (s *Store) ListSharedMarketNodes() ([]Node, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	rows, err := db.Query(`SELECT ` + saasNodeCols + ` FROM nodes WHERE enabled = 1 AND share_enabled = 1 AND api_enabled = 1 ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Node, 0)
	for rows.Next() {
		if n, err := scanSaaSNode(rows); err == nil {
			out = append(out, *n)
		}
	}
	return out, nil
}

func (s *Store) GetNode(id int64) (*Node, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	n, err := scanSaaSNode(db.QueryRow(`SELECT `+saasNodeCols+` FROM nodes WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return n, err
}

func (s *Store) GetNodesByIDs(ids []int64) ([]Node, error) {
	if len(ids) == 0 {
		return []Node{}, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	rows, err := db.Query(`SELECT `+saasNodeCols+` FROM nodes WHERE id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Node, 0, len(ids))
	for rows.Next() {
		if n, err := scanSaaSNode(rows); err == nil {
			out = append(out, *n)
		}
	}
	return out, nil
}

func (s *Store) GetNodeByOwnerAndUUID(ownerID int64, uuid string) (*Node, error) {
	if strings.TrimSpace(uuid) == "" {
		return nil, nil
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	n, err := scanSaaSNode(db.QueryRow(`SELECT `+saasNodeCols+` FROM nodes WHERE owner_id = ? AND node_uuid = ? LIMIT 1`, ownerID, uuid))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return n, err
}

func (s *Store) CountUserNodes(ownerID int64) int {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	var cnt int
	_ = db.QueryRow(`SELECT COUNT(*) FROM nodes WHERE owner_id = ?`, ownerID).Scan(&cnt)
	return cnt
}

func (s *Store) CreateNode(n Node) (int64, error) {
	if n.GroupName == "" {
		n.GroupName = "默认分组"
	}
	if n.ConnType == "" {
		n.ConnType = "reverse"
	}
	if n.RemoteCDPPort <= 0 {
		n.RemoteCDPPort = 9222
	}
	if n.ShareRegion == "" {
		n.ShareRegion = "Global"
	}
	if n.MaxConcurrentLeases <= 0 {
		n.MaxConcurrentLeases = 1
	}
	if n.IsolationMode == "" {
		n.IsolationMode = "exclusive_slot"
	}
	if n.CreatedAt == "" {
		n.CreatedAt = nowStr()
	}
	if strings.EqualFold(n.ClientType, "android") {
		n.APIEnabled = 0
		n.ShareEnabled = 0
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	res, err := db.Exec(`INSERT INTO nodes (
		owner_id, name, group_name, enabled, conn_type, node_uuid, fingerprint, is_source,
		remote_cdp_port, local_bind_port, cookie_count, auto_tunnel, status, network_mode,
		recommended_endpoint, wss_endpoint, edge_wss_secret, last_ip, ipv4_reachable, ipv6_reachable,
		client_type, api_enabled, share_enabled, share_title, share_region, share_tags,
		seller_price_per_hour_units, seller_price_per_gb_units, max_concurrent_leases, isolation_mode, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		n.OwnerID, n.Name, n.GroupName, n.Enabled, n.ConnType, n.NodeUUID, n.Fingerprint, n.IsSource,
		n.RemoteCDPPort, n.LocalBindPort, n.CookieCount, n.AutoTunnel, n.Status, n.NetworkMode,
		n.RecommendedEndpoint, n.WSSEndpoint, n.EdgeWSSSecret, n.LastIP, n.IPv4Reachable, n.IPv6Reachable,
		n.ClientType, n.APIEnabled, n.ShareEnabled, n.ShareTitle, n.ShareRegion, n.ShareTags,
		n.SellerPricePerHour, n.SellerPricePerGB, n.MaxConcurrentLeases, n.IsolationMode, n.CreatedAt)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) UpdateNode(n Node) error {
	if strings.EqualFold(n.ClientType, "android") {
		n.APIEnabled = 0
		n.ShareEnabled = 0
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`UPDATE nodes SET
		name=?, group_name=?, enabled=?, conn_type=?, is_source=?, auto_tunnel=?, network_mode=?,
		recommended_endpoint=?, wss_endpoint=?, edge_wss_secret=?, last_ip=?, ipv4_reachable=?, ipv6_reachable=?,
		client_type=?, api_enabled=?, share_enabled=?, share_title=?, share_region=?, share_tags=?,
		seller_price_per_hour_units=?, seller_price_per_gb_units=?, max_concurrent_leases=?
		WHERE id=?`,
		n.Name, n.GroupName, n.Enabled, n.ConnType, n.IsSource, n.AutoTunnel, n.NetworkMode,
		n.RecommendedEndpoint, n.WSSEndpoint, n.EdgeWSSSecret, n.LastIP, n.IPv4Reachable, n.IPv6Reachable,
		n.ClientType, n.APIEnabled, n.ShareEnabled, n.ShareTitle, n.ShareRegion, n.ShareTags,
		n.SellerPricePerHour, n.SellerPricePerGB, n.MaxConcurrentLeases, n.ID)
	return err
}

func (s *Store) UpdateNodeStatus(id int64, status string, cookieCount *int, touchSync bool) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	if cookieCount != nil && touchSync {
		_, _ = db.Exec(`UPDATE nodes SET status=?, cookie_count=?, last_sync=? WHERE id=?`, status, *cookieCount, nowStr(), id)
		return
	}
	if cookieCount != nil {
		_, _ = db.Exec(`UPDATE nodes SET status=?, cookie_count=? WHERE id=?`, status, *cookieCount, id)
		return
	}
	_, _ = db.Exec(`UPDATE nodes SET status=? WHERE id=?`, status, id)
}

func (s *Store) UpdateNodeRegion(id int64, region string) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`UPDATE nodes SET share_region=? WHERE id=?`, region, id)
	return err
}

func (s *Store) AddNodeOnlineSeconds(id, secs int64) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, _ = db.Exec(`UPDATE nodes SET online_seconds = online_seconds + ?, last_online_tick_at = ? WHERE id = ?`, secs, nowStr(), id)
}

func (s *Store) AddNodeTraffic(id, cdpRx, cdpTx, netRx, netTx int64, activeStreams *int) {
	s.AddNodeTrafficWithSpeed(id, cdpRx, cdpTx, netRx, netTx, activeStreams, -1)
}

func (s *Store) AddNodeTrafficWithSpeed(id, cdpRx, cdpTx, netRx, netTx int64, activeStreams *int, avgSpeedKbps int) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	if activeStreams != nil && avgSpeedKbps >= 0 {
		_, _ = db.Exec(`UPDATE nodes SET cdp_rx_bytes=cdp_rx_bytes+?, cdp_tx_bytes=cdp_tx_bytes+?, net_rx_bytes=net_rx_bytes+?, net_tx_bytes=net_tx_bytes+?, active_cdp_streams=?, avg_speed_kbps=?, last_metrics_at=? WHERE id=?`,
			cdpRx, cdpTx, netRx, netTx, *activeStreams, avgSpeedKbps, nowStr(), id)
		return
	}
	if activeStreams != nil {
		_, _ = db.Exec(`UPDATE nodes SET cdp_rx_bytes=cdp_rx_bytes+?, cdp_tx_bytes=cdp_tx_bytes+?, net_rx_bytes=net_rx_bytes+?, net_tx_bytes=net_tx_bytes+?, active_cdp_streams=?, last_metrics_at=? WHERE id=?`,
			cdpRx, cdpTx, netRx, netTx, *activeStreams, nowStr(), id)
		return
	}
	if avgSpeedKbps >= 0 {
		_, _ = db.Exec(`UPDATE nodes SET cdp_rx_bytes=cdp_rx_bytes+?, cdp_tx_bytes=cdp_tx_bytes+?, net_rx_bytes=net_rx_bytes+?, net_tx_bytes=net_tx_bytes+?, avg_speed_kbps=?, last_metrics_at=? WHERE id=?`,
			cdpRx, cdpTx, netRx, netTx, avgSpeedKbps, nowStr(), id)
		return
	}
	_, _ = db.Exec(`UPDATE nodes SET cdp_rx_bytes=cdp_rx_bytes+?, cdp_tx_bytes=cdp_tx_bytes+?, net_rx_bytes=net_rx_bytes+?, net_tx_bytes=net_tx_bytes+?, last_metrics_at=? WHERE id=?`,
		cdpRx, cdpTx, netRx, netTx, nowStr(), id)
}

func (s *Store) UpdateNodeLatency(id int64, latencyMs int) {
	if latencyMs <= 0 {
		return
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, _ = db.Exec(`UPDATE nodes SET avg_latency_ms=?, last_metrics_at=? WHERE id=?`, latencyMs, nowStr(), id)
}

func (s *Store) UpdateNodeLatencySpeed(id int64, latencyMs, speedKbps int) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	if latencyMs > 0 && speedKbps >= 0 {
		_, _ = db.Exec(`UPDATE nodes SET avg_latency_ms=?, avg_speed_kbps=?, last_metrics_at=? WHERE id=?`, latencyMs, speedKbps, nowStr(), id)
		return
	}
	if latencyMs > 0 {
		_, _ = db.Exec(`UPDATE nodes SET avg_latency_ms=?, last_metrics_at=? WHERE id=?`, latencyMs, nowStr(), id)
		return
	}
	if speedKbps >= 0 {
		_, _ = db.Exec(`UPDATE nodes SET avg_speed_kbps=?, last_metrics_at=? WHERE id=?`, speedKbps, nowStr(), id)
	}
}

func (s *Store) DeleteNode(id int64) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, _ = db.Exec(`DELETE FROM traffic_stats WHERE node_id=?`, id)
	_, err := db.Exec(`DELETE FROM nodes WHERE id=?`, id)
	return err
}

func (s *Store) ListNodeGroups(ownerID int64) []string {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	rows, err := db.Query(`SELECT DISTINCT group_name FROM nodes WHERE owner_id = ? AND group_name != '' ORDER BY group_name ASC`, ownerID)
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

// --- Leases ---

const leaseCols = `id, node_id, seller_id, buyer_id, status, lease_token, isolation_profile_id,
	channel_type, seller_level_code, seller_hour_units, buyer_hour_units, seller_gb_units, buyer_gb_units,
	platform_fee_bps, consumed_bytes, billed_bytes, billed_seconds, buyer_spent_units, seller_earned_units,
	platform_profit_units, started_at, last_billed_at, ended_at, end_reason`

func scanLease(sc interface{ Scan(dest ...any) error }) (*NodeLease, error) {
	var l NodeLease
	var ended, reason sql.NullString
	err := sc.Scan(
		&l.ID, &l.NodeID, &l.SellerID, &l.BuyerID, &l.Status, &l.LeaseToken, &l.IsolationProfileID,
		&l.ChannelType, &l.SellerLevelCode, &l.SellerHourUnits, &l.BuyerHourUnits, &l.SellerGBUnits, &l.BuyerGBUnits,
		&l.PlatformFeeBps, &l.ConsumedBytes, &l.BilledBytes, &l.BilledSeconds, &l.BuyerSpentUnits, &l.SellerEarnedUnits,
		&l.PlatformProfitUnits, &l.StartedAt, &l.LastBilledAt, &ended, &reason,
	)
	if err != nil {
		return nil, err
	}
	l.EndedAt = ended.String
	l.EndReason = reason.String
	l.FillYuan()
	return &l, nil
}

func (s *Store) CreateLease(l NodeLease) (*NodeLease, error) {
	ts := nowStr()
	if l.StartedAt == "" {
		l.StartedAt = ts
	}
	if l.LastBilledAt == "" {
		l.LastBilledAt = ts
	}
	if l.LeaseToken == "" {
		l.LeaseToken = edgeagent.GeneratePrefixedToken("lease_", 16)
	}
	if l.IsolationProfileID == "" {
		l.IsolationProfileID = edgeagent.GeneratePrefixedToken("iso_", 8)
	}

	id, err := func() (int64, error) {
		s.txMu.Lock()
		defer s.txMu.Unlock()

		s.mu.RLock()
		db := s.db
		s.mu.RUnlock()
		if db == nil {
			return 0, errors.New("database is not open")
		}

		tx, err := db.Begin()
		if err != nil {
			return 0, err
		}
		res, err := tx.Exec(`INSERT INTO node_leases (
			node_id, seller_id, buyer_id, status, lease_token, isolation_profile_id, channel_type, seller_level_code,
			seller_hour_units, buyer_hour_units, seller_gb_units, buyer_gb_units, platform_fee_bps, started_at, last_billed_at
		) VALUES (?, ?, ?, 'active', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			l.NodeID, l.SellerID, l.BuyerID, l.LeaseToken, l.IsolationProfileID, l.ChannelType, l.SellerLevelCode,
			l.SellerHourUnits, l.BuyerHourUnits, l.SellerGBUnits, l.BuyerGBUnits, l.PlatformFeeBps, l.StartedAt, l.LastBilledAt)
		if err != nil {
			_ = tx.Rollback()
			return 0, err
		}
		newID, _ := res.LastInsertId()
		_, _ = tx.Exec(`UPDATE nodes SET active_lease_count = active_lease_count + 1 WHERE id = ?`, l.NodeID)
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		return newID, nil
	}()
	if err != nil {
		return nil, err
	}
	return s.GetLease(id)
}

func (s *Store) GetLease(id int64) (*NodeLease, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	l, err := scanLease(db.QueryRow(`SELECT `+leaseCols+` FROM node_leases WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return l, err
}

func (s *Store) GetActiveLeaseForBuyerAndNode(buyerID, nodeID int64) (*NodeLease, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	l, err := scanLease(db.QueryRow(`SELECT `+leaseCols+` FROM node_leases WHERE buyer_id = ? AND node_id = ? AND status = 'active' LIMIT 1`, buyerID, nodeID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return l, err
}

func (s *Store) ListLeases(userID int64, activeOnly bool) ([]NodeLease, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	query := `SELECT ` + leaseCols + ` FROM node_leases`
	var args []any
	var conds []string
	if userID > 0 {
		conds = append(conds, "(buyer_id = ? OR seller_id = ?)")
		args = append(args, userID, userID)
	}
	if activeOnly {
		conds = append(conds, "status = 'active'")
	}
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += " ORDER BY id DESC LIMIT 200"
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]NodeLease, 0)
	for rows.Next() {
		if l, err := scanLease(rows); err == nil {
			out = append(out, *l)
		}
	}
	return out, nil
}

func (s *Store) CountUserActiveLeases(buyerID int64) int {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	var cnt int
	_ = db.QueryRow(`SELECT COUNT(*) FROM node_leases WHERE buyer_id = ? AND status = 'active'`, buyerID).Scan(&cnt)
	return cnt
}

func (s *Store) AddLeaseConsumedBytes(leaseID, deltaBytes int64) {
	if leaseID <= 0 || deltaBytes <= 0 {
		return
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, _ = db.Exec(`UPDATE node_leases SET consumed_bytes = consumed_bytes + ? WHERE id = ?`, deltaBytes, leaseID)
}

func (s *Store) UpdateLeaseBilling(leaseID, billedSecAdd, billedBytesAdd, buyerSpentAdd, sellerEarnedAdd, profitAdd int64) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, _ = db.Exec(`UPDATE node_leases SET
		billed_seconds = billed_seconds + ?,
		billed_bytes = billed_bytes + ?,
		buyer_spent_units = buyer_spent_units + ?,
		seller_earned_units = seller_earned_units + ?,
		platform_profit_units = platform_profit_units + ?,
		last_billed_at = ?
		WHERE id = ?`, billedSecAdd, billedBytesAdd, buyerSpentAdd, sellerEarnedAdd, profitAdd, nowStr(), leaseID)
}

func (s *Store) StopLease(leaseID int64, status, reason string) error {
	if status == "" {
		status = "ended"
	}
	s.txMu.Lock()
	defer s.txMu.Unlock()

	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	if db == nil {
		return errors.New("database is not open")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	var nodeID int64
	var curStatus string
	if err := tx.QueryRow(`SELECT node_id, status FROM node_leases WHERE id = ?`, leaseID).Scan(&nodeID, &curStatus); err != nil {
		_ = tx.Rollback()
		return err
	}
	if curStatus != "active" {
		_ = tx.Rollback()
		return nil
	}
	_, err = tx.Exec(`UPDATE node_leases SET status=?, ended_at=?, end_reason=? WHERE id=?`, status, nowStr(), reason, leaseID)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	_, _ = tx.Exec(`UPDATE nodes SET active_lease_count = CASE WHEN active_lease_count > 0 THEN active_lease_count - 1 ELSE 0 END WHERE id = ?`, nodeID)
	return tx.Commit()
}

// --- Recharge Orders ---

func (s *Store) CreateRechargeOrder(userID int64, channel string, amountUnits int64, payURL, qrText, remark string) (*RechargeOrder, error) {
	orderNo := fmt.Sprintf("RCH%s%s", time.Now().Format("20060102150405"), strings.ToUpper(edgeagent.GeneratePrefixedToken("", 3)))
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	res, err := db.Exec(`INSERT INTO recharge_orders (order_no, user_id, channel, amount_units, status, pay_url, qr_code_text, created_at, remark)
		VALUES (?, ?, ?, ?, 'pending', ?, ?, ?, ?)`, orderNo, userID, channel, amountUnits, payURL, qrText, nowStr(), remark)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return s.GetRechargeOrderByID(id)
}

func scanOrder(sc interface{ Scan(dest ...any) error }) (*RechargeOrder, error) {
	var o RechargeOrder
	var purl, qr, ext, paid, rmk sql.NullString
	if err := sc.Scan(&o.ID, &o.OrderNo, &o.UserID, &o.Channel, &o.AmountUnits, &o.Status, &purl, &qr, &ext, &o.CreatedAt, &paid, &rmk); err != nil {
		return nil, err
	}
	o.PayURL = purl.String
	o.QRCodeText = qr.String
	o.ExternalTradeNo = ext.String
	o.PaidAt = paid.String
	o.Remark = rmk.String
	o.AmountYuan = UnitsToYuanStr(o.AmountUnits)
	return &o, nil
}

const orderCols = `id, order_no, user_id, channel, amount_units, status, pay_url, qr_code_text, external_trade_no, created_at, paid_at, remark`

func (s *Store) GetRechargeOrderByID(id int64) (*RechargeOrder, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	o, err := scanOrder(db.QueryRow(`SELECT `+orderCols+` FROM recharge_orders WHERE id=?`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return o, err
}

func (s *Store) GetRechargeOrderByNo(orderNo string) (*RechargeOrder, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	o, err := scanOrder(db.QueryRow(`SELECT `+orderCols+` FROM recharge_orders WHERE order_no=?`, orderNo))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return o, err
}

func (s *Store) ListRechargeOrders(userID int64, limit int) ([]RechargeOrder, error) {
	if limit <= 0 {
		limit = 100
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	var (
		rows *sql.Rows
		err  error
	)
	if userID > 0 {
		rows, err = db.Query(`SELECT `+orderCols+` FROM recharge_orders WHERE user_id=? ORDER BY id DESC LIMIT ?`, userID, limit)
	} else {
		rows, err = db.Query(`SELECT `+orderCols+` FROM recharge_orders ORDER BY id DESC LIMIT ?`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]RechargeOrder, 0)
	for rows.Next() {
		if o, err := scanOrder(rows); err == nil {
			out = append(out, *o)
		}
	}
	return out, nil
}

func (s *Store) UpdateRechargeOrderStatus(id int64, status, extTradeNo, remark string, setPaidAt bool) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	if setPaidAt {
		_, err := db.Exec(`UPDATE recharge_orders SET status=?, external_trade_no=?, remark=?, paid_at=? WHERE id=?`, status, extTradeNo, remark, nowStr(), id)
		return err
	}
	_, err := db.Exec(`UPDATE recharge_orders SET status=?, external_trade_no=?, remark=? WHERE id=?`, status, extTradeNo, remark, id)
	return err
}

func (s *Store) DeleteRechargeOrder(id int64) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`DELETE FROM recharge_orders WHERE id=?`, id)
	return err
}

// --- Sync Policies & Cookie Policy & Logs ---

func (s *Store) GetCookiePolicy(ownerID int64) chromiumsync.CookiePolicyConfig {
	prefix := fmt.Sprintf("u%d_", ownerID)
	get := func(k, def string) string {
		if v, ok := s.GetSetting(prefix + k); ok {
			return v
		}
		return s.GetSettingDefault(k, def)
	}
	var dl, cd, ck []string
	_ = json.Unmarshal([]byte(get("cookie_domain_list", "[]")), &dl)
	_ = json.Unmarshal([]byte(get("cookie_cleanup_domains", "[]")), &cd)
	_ = json.Unmarshal([]byte(get("cookie_cleanup_keywords", "[]")), &ck)
	days, _ := strconv.Atoi(get("cookie_cleanup_days", "30"))
	return chromiumsync.CookiePolicyConfig{
		DomainMode:        get("cookie_domain_mode", "all"),
		DomainList:        dl,
		CleanupEnabled:    get("cookie_cleanup_enabled", "0") == "1",
		CleanupMaxAgeDays: days,
		CleanupDomains:    cd,
		CleanupKeywords:   ck,
		CleanupSession:    get("cookie_cleanup_session", "0") == "1",
	}
}

func (s *Store) SaveCookiePolicy(ownerID int64, p chromiumsync.CookiePolicyConfig) {
	prefix := fmt.Sprintf("u%d_", ownerID)
	dl, _ := json.Marshal(p.DomainList)
	cd, _ := json.Marshal(p.CleanupDomains)
	ck, _ := json.Marshal(p.CleanupKeywords)
	_ = s.SetSetting(prefix+"cookie_domain_mode", p.DomainMode)
	_ = s.SetSetting(prefix+"cookie_domain_list", string(dl))
	_ = s.SetSetting(prefix+"cookie_cleanup_enabled", strconv.Itoa(boolInt(p.CleanupEnabled)))
	_ = s.SetSetting(prefix+"cookie_cleanup_days", strconv.Itoa(p.CleanupMaxAgeDays))
	_ = s.SetSetting(prefix+"cookie_cleanup_domains", string(cd))
	_ = s.SetSetting(prefix+"cookie_cleanup_keywords", string(ck))
	_ = s.SetSetting(prefix+"cookie_cleanup_session", strconv.Itoa(boolInt(p.CleanupSession)))
}

func (s *Store) ListSyncPolicies(ownerID int64) ([]SyncPolicy, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	var (
		rows *sql.Rows
		err  error
	)
	if ownerID > 0 {
		rows, err = db.Query(`SELECT id, owner_id, name, enabled, interval_minutes, sync_type, source_type, source_id, source_group, target_type, target_ids, target_group, created_at, last_run FROM sync_policies WHERE owner_id=? ORDER BY id ASC`, ownerID)
	} else {
		rows, err = db.Query(`SELECT id, owner_id, name, enabled, interval_minutes, sync_type, source_type, source_id, source_group, target_type, target_ids, target_group, created_at, last_run FROM sync_policies ORDER BY id ASC`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SyncPolicy, 0)
	for rows.Next() {
		var p SyncPolicy
		var sg, tids, tg, ca, lr sql.NullString
		if rows.Scan(&p.ID, &p.OwnerID, &p.Name, &p.Enabled, &p.IntervalMinutes, &p.SyncType, &p.SourceType, &p.SourceID, &sg, &p.TargetType, &tids, &tg, &ca, &lr) == nil {
			p.SourceGroup = sg.String
			p.TargetIDs = tids.String
			if p.TargetIDs == "" {
				p.TargetIDs = "[]"
			}
			p.TargetGroup = tg.String
			p.CreatedAt = ca.String
			p.LastRun = lr.String
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *Store) GetSyncPolicy(id int64) (*SyncPolicy, error) {
	all, err := s.ListSyncPolicies(0)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].ID == id {
			return &all[i], nil
		}
	}
	return nil, nil
}

func (s *Store) CreateSyncPolicy(p SyncPolicy) (int64, error) {
	if p.IntervalMinutes <= 0 {
		p.IntervalMinutes = 15
	}
	if p.TargetIDs == "" {
		p.TargetIDs = "[]"
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	res, err := db.Exec(`INSERT INTO sync_policies (owner_id, name, enabled, interval_minutes, sync_type, source_type, source_id, source_group, target_type, target_ids, target_group, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.OwnerID, p.Name, p.Enabled, p.IntervalMinutes, p.SyncType, p.SourceType, p.SourceID, p.SourceGroup, p.TargetType, p.TargetIDs, p.TargetGroup, nowStr())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) UpdateSyncPolicy(p SyncPolicy) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`UPDATE sync_policies SET name=?, enabled=?, interval_minutes=?, sync_type=?, source_type=?, source_id=?, source_group=?, target_type=?, target_ids=?, target_group=? WHERE id=? AND owner_id=?`,
		p.Name, p.Enabled, p.IntervalMinutes, p.SyncType, p.SourceType, p.SourceID, p.SourceGroup, p.TargetType, p.TargetIDs, p.TargetGroup, p.ID, p.OwnerID)
	return err
}

func (s *Store) UpdateSyncPolicyLastRun(id int64) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, _ = db.Exec(`UPDATE sync_policies SET last_run=? WHERE id=?`, nowStr(), id)
}

func (s *Store) DeleteSyncPolicy(id, ownerID int64) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`DELETE FROM sync_policies WHERE id=? AND owner_id=?`, id, ownerID)
	return err
}

func (s *Store) AddSyncLog(l SyncLog) {
	if l.Timestamp == "" {
		l.Timestamp = nowStr()
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, _ = db.Exec(`INSERT INTO sync_logs (owner_id, timestamp, source_node, target_nodes, cookie_count, duration, status, details)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, l.OwnerID, l.Timestamp, l.SourceNode, l.TargetNodes, l.CookieCount, l.Duration, l.Status, l.Details)
}

func (s *Store) ListSyncLogs(ownerID int64, limit int) ([]SyncLog, error) {
	if limit <= 0 {
		limit = 100
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	rows, err := db.Query(`SELECT id, owner_id, timestamp, source_node, target_nodes, cookie_count, duration, status, details FROM sync_logs WHERE owner_id=? ORDER BY id DESC LIMIT ?`, ownerID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SyncLog, 0)
	for rows.Next() {
		var l SyncLog
		var src, tgt, dur, det sql.NullString
		if rows.Scan(&l.ID, &l.OwnerID, &l.Timestamp, &src, &tgt, &l.CookieCount, &dur, &l.Status, &det) == nil {
			l.SourceNode = src.String
			l.TargetNodes = tgt.String
			l.Duration = dur.String
			l.Details = det.String
			out = append(out, l)
		}
	}
	return out, nil
}

func (s *Store) ClearSyncLogs(ownerID int64) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`DELETE FROM sync_logs WHERE owner_id=?`, ownerID)
	return err
}

// --- Traffic & Audit Logs ---

func (s *Store) UpsertTrafficStat(ownerID, nodeID, leaseID int64, bucketHour, channelType string, rx, tx, req, dur int64) {
	s.mu.RLock()
	db := s.db
	isMySQL := s.dbType == "mysql"
	s.mu.RUnlock()
	if isMySQL {
		_, _ = db.Exec(`INSERT INTO traffic_stats (owner_id, node_id, lease_id, bucket_hour, channel_type, rx_bytes, tx_bytes, request_count, duration_sec)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON DUPLICATE KEY UPDATE rx_bytes=rx_bytes+VALUES(rx_bytes), tx_bytes=tx_bytes+VALUES(tx_bytes), request_count=request_count+VALUES(request_count), duration_sec=duration_sec+VALUES(duration_sec)`,
			ownerID, nodeID, leaseID, bucketHour, channelType, rx, tx, req, dur)
		return
	}
	_, _ = db.Exec(`INSERT INTO traffic_stats (owner_id, node_id, lease_id, bucket_hour, channel_type, rx_bytes, tx_bytes, request_count, duration_sec)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(node_id, lease_id, bucket_hour, channel_type) DO UPDATE SET rx_bytes=rx_bytes+excluded.rx_bytes, tx_bytes=tx_bytes+excluded.tx_bytes, request_count=request_count+excluded.request_count, duration_sec=duration_sec+excluded.duration_sec`,
		ownerID, nodeID, leaseID, bucketHour, channelType, rx, tx, req, dur)
}

func (s *Store) QueryTrafficStats(ownerID int64, sinceHour string) ([]TrafficStat, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	var (
		rows *sql.Rows
		err  error
	)
	if ownerID > 0 {
		rows, err = db.Query(`SELECT id, owner_id, node_id, lease_id, bucket_hour, channel_type, rx_bytes, tx_bytes, request_count, duration_sec FROM traffic_stats WHERE owner_id=? AND bucket_hour>=? ORDER BY bucket_hour ASC`, ownerID, sinceHour)
	} else {
		rows, err = db.Query(`SELECT id, owner_id, node_id, lease_id, bucket_hour, channel_type, rx_bytes, tx_bytes, request_count, duration_sec FROM traffic_stats WHERE bucket_hour>=? ORDER BY bucket_hour ASC`, sinceHour)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TrafficStat, 0)
	for rows.Next() {
		var r TrafficStat
		if rows.Scan(&r.ID, &r.OwnerID, &r.NodeID, &r.LeaseID, &r.BucketHour, &r.ChannelType, &r.RxBytes, &r.TxBytes, &r.RequestCount, &r.DurationSec) == nil {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *Store) RecordAudit(actorID int64, actorUsername, action, targetType, targetID, ip, status string, detail map[string]any) {
	raw, _ := json.Marshal(detail)
	if len(raw) == 0 || string(raw) == "null" {
		raw = []byte("{}")
	}
	if actorUsername == "" {
		actorUsername = "anonymous"
	}
	if status == "" {
		status = "ok"
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, _ = db.Exec(`INSERT INTO audit_logs (actor_id, actor_username, action, target_type, target_id, ip, status, detail_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		actorID, actorUsername, action, targetType, targetID, ip, status, string(raw), nowStr())
}

func (s *Store) QueryAuditLogs(actorID int64, action, status string, limit int) ([]AuditLog, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	query := `SELECT id, actor_id, actor_username, action, target_type, target_id, ip, status, detail_json, created_at FROM audit_logs`
	var conds []string
	var args []any
	if actorID > 0 {
		conds = append(conds, "actor_id = ?")
		args = append(args, actorID)
	}
	if action != "" {
		conds = append(conds, "action = ?")
		args = append(args, action)
	}
	if status != "" {
		conds = append(conds, "status = ?")
		args = append(args, status)
	}
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit)
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AuditLog, 0)
	for rows.Next() {
		var l AuditLog
		var tt, tid, ip, det sql.NullString
		if rows.Scan(&l.ID, &l.ActorID, &l.ActorUsername, &l.Action, &tt, &tid, &ip, &l.Status, &det, &l.CreatedAt) == nil {
			l.TargetType = tt.String
			l.TargetID = tid.String
			l.IP = ip.String
			l.DetailJSON = det.String
			out = append(out, l)
		}
	}
	return out, nil
}

// --- OAuth / OIDC Identity Binding (user_oauth_identities) ---

func (s *Store) GetUserByEmail(email string) (*User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return nil, nil
	}
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	u, err := scanUser(db.QueryRow(`SELECT `+userCols+` FROM users WHERE LOWER(email) = ? LIMIT 1`, email))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return u, err
}

func (s *Store) CreateOAuthUser(username, email string, planID int64, initialBalance int64) (*User, error) {
	username = strings.TrimSpace(username)
	email = strings.ToLower(strings.TrimSpace(email))
	if username == "" {
		if local, _, ok := strings.Cut(email, "@"); ok && local != "" {
			username = local
		} else {
			username = "user_" + edgeagent.GeneratePrefixedToken("", 4)
		}
	}
	if planID <= 0 {
		planID = 1
	}
	inviteCode := strings.ToUpper(edgeagent.GeneratePrefixedToken("", 4))
	apiKey := edgeagent.GeneratePrefixedToken("saas_api_", 20)
	joinToken := edgeagent.GeneratePrefixedToken("saas_join_", 20)

	var emailArg any
	if email != "" {
		emailArg = email
	}

	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()

	// Empty password_hash signifies SSO-only account until a local password is set.
	res, err := db.Exec(`INSERT INTO users (
		username, email, email_verified, password_hash, role, status, plan_id,
		invite_code, invited_by_id, level_id, balance_units, api_key, cluster_join_token, created_at
	) VALUES (?, ?, 1, '', 'user', 'active', ?, ?, 0, 1, ?, ?, ?, ?)`,
		username, emailArg, planID, inviteCode, initialBalance, apiKey, joinToken, nowStr())
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	if initialBalance > 0 {
		s.AppendLedger(id, 0, 0, "welcome_bonus", initialBalance, initialBalance, 0, "OIDC 统一登录新用户注册体验金")
	}
	return s.GetUserByID(id)
}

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

func (s *Store) ListOAuthIdentitiesByUser(userID int64) ([]oidcauth.IdentityRecord, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	rows, err := db.Query(`SELECT id, user_id, provider, provider_sub, email, linked_at
		FROM user_oauth_identities WHERE user_id = ? ORDER BY id ASC`, userID)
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

func (s *Store) ListAllOAuthIdentities() (map[int64][]oidcauth.IdentityRecord, error) {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	rows, err := db.Query(`SELECT id, user_id, provider, provider_sub, email, linked_at
		FROM user_oauth_identities ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64][]oidcauth.IdentityRecord)
	for rows.Next() {
		var rec oidcauth.IdentityRecord
		var email, linkedAt sql.NullString
		if rows.Scan(&rec.ID, &rec.UserID, &rec.Provider, &rec.ProviderSub, &email, &linkedAt) == nil {
			rec.Email = email.String
			rec.LinkedAt = linkedAt.String
			out[rec.UserID] = append(out[rec.UserID], rec)
		}
	}
	return out, nil
}

func (s *Store) CountOAuthIdentitiesByUser(userID int64) int {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	var cnt int
	_ = db.QueryRow(`SELECT COUNT(*) FROM user_oauth_identities WHERE user_id = ?`, userID).Scan(&cnt)
	return cnt
}

func (s *Store) LinkOAuthIdentity(userID int64, provider, providerSub, email string) error {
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

func (s *Store) UnlinkOAuthIdentity(userID int64, provider, providerSub string) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	_, err := db.Exec(`DELETE FROM user_oauth_identities WHERE user_id = ? AND provider = ? AND provider_sub = ?`,
		userID, strings.TrimSpace(provider), strings.TrimSpace(providerSub))
	return err
}

