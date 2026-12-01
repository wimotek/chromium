package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type DatabaseConfig struct {
	Driver string `json:"driver"` // "sqlite3" or "mysql"
	DSN    string `json:"dsn"`
}

type RedisConfig struct {
	Enabled  bool   `json:"enabled"`
	Addr     string `json:"addr"`
	Password string `json:"password,omitempty"`
	DB       int    `json:"db"`
}

type OAuthConfig struct {
	Enabled       bool   `json:"enabled"`
	AutoRedirect  bool   `json:"auto_redirect"`
	LoginMode     string `json:"login_mode"` // "direct_redirect" (Mode A) or "local_button" (Mode B)
	IssuerURL     string `json:"issuer_url"`
	ClientID      string `json:"client_id"`
	ClientSecret  string `json:"client_secret,omitempty"`
	RedirectURI   string `json:"redirect_uri"`
	WebhookSecret string `json:"webhook_secret,omitempty"`
	AppName       string `json:"app_name"`
}

type TurnstileConfig struct {
	Enabled   bool   `json:"enabled"`
	SiteKey   string `json:"site_key"`
	SecretKey string `json:"secret_key,omitempty"`
}

type AntiBotConfig struct {
	Mode               string `json:"mode"` // "builtin", "turnstile", "off"
	LoginMaxAttempts   int    `json:"login_max_attempts"`
	LoginWindowMinutes int    `json:"login_window_minutes"`
	RedirectRatePerMin int    `json:"redirect_rate_per_min"`
}

type InterstitialConfig struct {
	Preset            string `json:"preset"`
	CountdownSeconds  int    `json:"countdown_seconds"`
	BrandName         string `json:"brand_name"`
	Headline          string `json:"headline"`
	Subtitle          string `json:"subtitle"`
	CtaText           string `json:"cta_text"`
	SafetyTip         string `json:"safety_tip"`
	PrimaryColor      string `json:"primary_color"`
	ShowTargetUrl     bool   `json:"show_target_url"`
	ShowSecurityBadge bool   `json:"show_security_badge"`
	ShowWechatTip     bool   `json:"show_wechat_tip"`
	UseCustomHtml     bool   `json:"use_custom_html"`
	CustomHtml        string `json:"custom_html"`
}

type InvalidInterstitialConfig struct {
	Enabled         bool   `json:"enabled"`
	Preset          string `json:"preset"`
	BrandName       string `json:"brand_name"`
	Headline        string `json:"headline"`
	Subtitle        string `json:"subtitle"`
	StatusNote      string `json:"status_note"`
	RetryText       string `json:"retry_text"`
	SupportContact  string `json:"support_contact"`
	PrimaryColor    string `json:"primary_color"`
	ShowErrorReason bool   `json:"show_error_reason"`
	ShowTargetUrl   bool   `json:"show_target_url"`
	ShowDirectLink  bool   `json:"show_direct_link"`
	UseCustomHtml   bool   `json:"use_custom_html"`
	CustomHtml      string `json:"custom_html"`
}

type CronTaskConfig struct {
	Key             string `json:"key"`
	Name            string `json:"name"`
	CronExpression  string `json:"cron_expression"`
	RetentionPolicy string `json:"retention_policy"`
	Enabled         bool   `json:"enabled"`
}

type HealthCheckConfig struct {
	Enabled           bool `json:"enabled"`
	AutoCheckOnCreate bool `json:"auto_check_on_create"`
	TimeoutSeconds    int  `json:"timeout_seconds"`
}

type TierPolicy struct {
	Tier        string `json:"tier"`
	Label       string `json:"label"`
	MaxLinks    *int   `json:"maxLinks"`
	AllowApiMcp bool   `json:"allowApiMcp"`
	Description string `json:"description"`
}

type SMTPConfig struct {
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Encryption string `json:"encryption"` // "starttls", "ssl", "none"
	Username   string `json:"username"`
	Password   string `json:"password,omitempty"`
	From       string `json:"from"`
	FromName   string `json:"from_name"`
}

type Config struct {
	Initialized              bool                      `json:"initialized"`
	IssuerURL                string                    `json:"issuer_url"`
	AdminPath                string                    `json:"admin_path"`
	AllowRegistration        bool                      `json:"allow_registration"`
	RequireEmailVerification bool                      `json:"require_email_verification"`
	RootRedirectEnabled      bool                      `json:"root_redirect_enabled"`
	RootRedirectURL          string                    `json:"root_redirect_url"`
	TrustedDeviceDays        int                       `json:"trusted_device_days"`
	AuditRetentionDays       int                       `json:"audit_retention_days"`
	AuditMaxRows             int                       `json:"audit_max_rows"`
	BackupRetentionCount     int                       `json:"backup_retention_count"`
	SessionSecret            string                    `json:"session_secret"`
	SEOIndexNowKey           string                    `json:"seo_indexnow_key"`
	Database                 DatabaseConfig            `json:"database"`
	Redis                    RedisConfig               `json:"redis"`
	SMTP                     SMTPConfig                `json:"smtp"`
	OAuth                    OAuthConfig               `json:"oauth"`
	Turnstile                TurnstileConfig           `json:"turnstile"`
	AntiBot                  AntiBotConfig             `json:"anti_bot"`
	HealthCheck              HealthCheckConfig         `json:"health_check"`
	TierPolicies             []TierPolicy              `json:"tier_policies"`
	Interstitial             InterstitialConfig        `json:"interstitial"`
	InvalidInterstitial      InvalidInterstitialConfig `json:"invalid_interstitial"`
	CronTasks                []CronTaskConfig          `json:"cron_tasks"`
}

func (c Config) IssuerHostname() string {
	u, err := url.Parse(c.IssuerURL)
	if err != nil || u.Hostname() == "" {
		return "localhost"
	}
	return u.Hostname()
}

func (c Config) EffectiveOAuthIssuer() string {
	if v := strings.TrimSpace(c.OAuth.IssuerURL); v != "" {
		return strings.TrimRight(v, "/")
	}
	if v := strings.TrimSpace(os.Getenv("OAUTH_ISSUER")); v != "" {
		return strings.TrimRight(v, "/")
	}
	return "https://auth.wimotek.com"
}

func (c Config) EffectiveOAuthClientID() string {
	if v := strings.TrimSpace(c.OAuth.ClientID); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("OAUTH_CLIENT_ID")); v != "" {
		return v
	}
	return "wimotek_c41ac24274c6"
}

func (c Config) EffectiveOAuthSecret() string {
	if v := strings.TrimSpace(c.OAuth.ClientSecret); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("OAUTH_CLIENT_SECRET")); v != "" {
		return v
	}
	return strings.TrimSpace(os.Getenv("OAUTH_SECRET"))
}

func (c Config) EffectiveOAuthLoginMode() string {
	switch strings.ToLower(strings.TrimSpace(c.OAuth.LoginMode)) {
	case "direct_redirect":
		return "direct_redirect"
	case "local_button":
		return "local_button"
	}
	if c.OAuth.AutoRedirect {
		return "direct_redirect"
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("OAUTH_LOGIN_MODE"))) {
	case "direct_redirect":
		return "direct_redirect"
	case "local_button":
		return "local_button"
	}
	return "local_button"
}

func (c Config) EffectiveOAuthRedirectURI() string {
	if v := strings.TrimSpace(c.OAuth.RedirectURI); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("OAUTH_REDIRECT_URI")); v != "" {
		return v
	}
	if strings.TrimSpace(c.IssuerURL) != "" {
		return strings.TrimRight(strings.TrimSpace(c.IssuerURL), "/") + "/auth/callback"
	}
	return "https://wimotek.com/auth/callback"
}

func (c Config) EffectiveWebhookSecret() string {
	if v := strings.TrimSpace(c.OAuth.WebhookSecret); v != "" {
		return v
	}
	return strings.TrimSpace(os.Getenv("OAUTH_WEBHOOK_SECRET"))
}

func (c Config) EffectiveTurnstileSiteKey() string {
	if v := strings.TrimSpace(os.Getenv("TURNSTILE_SITE_KEY")); v != "" {
		return v
	}
	return strings.TrimSpace(c.Turnstile.SiteKey)
}

func (c Config) EffectiveTurnstileSecretKey() string {
	if v := strings.TrimSpace(os.Getenv("TURNSTILE_SECRET_KEY")); v != "" {
		return v
	}
	return strings.TrimSpace(c.Turnstile.SecretKey)
}

func (c Config) EffectiveSMTPHost() string {
	if v := strings.TrimSpace(c.SMTP.Host); v != "" {
		return v
	}
	return strings.TrimSpace(os.Getenv("SMTP_HOST"))
}

func (c Config) EffectiveSMTPUsername() string {
	if v := strings.TrimSpace(c.SMTP.Username); v != "" {
		return v
	}
	return strings.TrimSpace(os.Getenv("SMTP_USER"))
}

func (c Config) EffectiveSMTPPassword() string {
	if v := strings.TrimSpace(c.SMTP.Password); v != "" {
		return v
	}
	return strings.TrimSpace(os.Getenv("SMTP_PASS"))
}

func (c Config) EffectiveSMTPFrom() string {
	if v := strings.TrimSpace(c.SMTP.From); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("SMTP_FROM")); v != "" {
		return v
	}
	return c.EffectiveSMTPUsername()
}

func (c Config) EffectiveSMTPFromName() string {
	if v := strings.TrimSpace(c.SMTP.FromName); v != "" {
		return v
	}
	return "wimotek/url"
}

func (c Config) EffectiveSMTPEncryption() string {
	switch strings.ToLower(strings.TrimSpace(c.SMTP.Encryption)) {
	case "ssl", "smtps":
		return "ssl"
	case "none", "plain":
		return "none"
	case "starttls", "tls":
		return "starttls"
	}
	if c.SMTP.Port == 465 {
		return "ssl"
	}
	return "starttls"
}

func (c Config) IsSMTPConfigured() bool {
	return c.EffectiveSMTPHost() != "" && c.EffectiveSMTPFrom() != ""
}

// CanUserUseApiMcp resolves effective API & MCP permission:
// admins/super_admins are always allowed; explicit per-user override ("enabled" / "disabled")
// takes precedence over tier policy; otherwise inherits tier's AllowApiMcp (free defaults to false).
func (c Config) CanUserUseApiMcp(role, tier, override string) bool {
	if role == "super_admin" || role == "admin" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(override)) {
	case "disabled":
		return false
	case "enabled":
		return true
	}
	policies := c.TierPolicies
	if len(policies) == 0 {
		policies = DefaultTierPolicies()
	}
	for _, p := range policies {
		if p.Tier == tier {
			return p.AllowApiMcp
		}
	}
	return tier != "free"
}

// IsOAuthActive returns true only when OAuth is explicitly enabled AND has a valid secret + issuer + client_id.
// This guarantees first-run deployments never enter an OAuth redirect loop before credentials are configured.
func (c Config) IsOAuthActive() bool {
	return c.OAuth.Enabled &&
		c.EffectiveOAuthIssuer() != "" &&
		c.EffectiveOAuthClientID() != "" &&
		c.EffectiveOAuthSecret() != ""
}

func DefaultInterstitialConfig() InterstitialConfig {
	return InterstitialConfig{
		Preset:            "safety_gate",
		CountdownSeconds:  3,
		BrandName:         "wimotek/url",
		Headline:          "您即将离开当前站点，前往外部链接",
		Subtitle:          "请确认目标网站域名可信，谨防钓鱼与账号风险。",
		CtaText:           "继续前往目标网站",
		SafetyTip:         "安全提示：目标链接已通过协议校验，请勿在陌生页面输入敏感密码。",
		PrimaryColor:      "#2563EB",
		ShowTargetUrl:     true,
		ShowSecurityBadge: true,
		ShowWechatTip:     false,
		UseCustomHtml:     false,
		CustomHtml:        "",
	}
}

func DefaultInvalidInterstitialConfig() InvalidInterstitialConfig {
	return InvalidInterstitialConfig{
		Enabled:         true,
		Preset:          "maintenance_notice",
		BrandName:       "wimotek/url",
		Headline:        "目标网址暂时无法访问，正在等待恢复",
		Subtitle:        "系统已检测到该短链接指向的目标页面当前出现访问异常，为避免您的浏览器长时间等待卡死，已为您自动拦截并展示此提示页。",
		StatusNote:      "我们正在持续自动巡检目标网址可用性，一旦目标服务恢复正常，访问此短链接将自动恢复跳转。",
		RetryText:       "重新检测并刷新",
		SupportContact:  "如需帮助或反馈失效链接，请联系链接发布方或管理员。",
		PrimaryColor:    "#D97706",
		ShowErrorReason: true,
		ShowTargetUrl:   true,
		ShowDirectLink:  true,
		UseCustomHtml:   false,
		CustomHtml:      "",
	}
}

func DefaultCronTasks() []CronTaskConfig {
	return []CronTaskConfig{
		{
			Key:             "db_backup",
			Name:            "数据库一致性自动备份",
			CronExpression:  "0 3 * * *",
			RetentionPolicy: "保留最近 14 份备份快照",
			Enabled:         true,
		},
		{
			Key:             "audit_rotate",
			Name:            "审计日志滚动归档与清理",
			CronExpression:  "30 3 * * *",
			RetentionPolicy: "保留最近 30 天 JSONL 归档",
			Enabled:         true,
		},
		{
			Key:             "expired_cleanup",
			Name:            "过期短链停用与缓存清理",
			CronExpression:  "0 * * * *",
			RetentionPolicy: "每小时清理过期缓存键值",
			Enabled:         true,
		},
		{
			Key:             "url_health_check",
			Name:            "自动失效网址巡检与标记",
			CronExpression:  "0 */6 * * *",
			RetentionPolicy: "自动检测 DNS 失败/超时/404/5xx 并标记为无效网址",
			Enabled:         true,
		},
	}
}

func intPtr(v int) *int {
	return &v
}

func DefaultTierPolicies() []TierPolicy {
	return []TierPolicy{
		{Tier: "free", Label: "免费版 (Free)", MaxLinks: intPtr(5), AllowApiMcp: false, Description: "基础团队成员配额，默认禁用 API 与 MCP 接口"},
		{Tier: "pro", Label: "专业版 (Pro)", MaxLinks: intPtr(50), AllowApiMcp: true, Description: "营销与运营成员配额，开放品牌域名及 API / MCP"},
		{Tier: "enterprise", Label: "企业版 (Enterprise)", MaxLinks: intPtr(500), AllowApiMcp: true, Description: "高级业务线配额，开放专属域名与全量 API / MCP"},
		{Tier: "unlimited", Label: "无限制 (Unlimited)", MaxLinks: nil, AllowApiMcp: true, Description: "管理员及核心系统账号，无短链与接口限制"},
	}
}

type Manager struct {
	mu         sync.RWMutex
	configPath string
	lockPath   string
	current    Config
}

func NewManager(configPath, lockPath string) *Manager {
	return &Manager{
		configPath: configPath,
		lockPath:   lockPath,
	}
}

func DefaultConfig(dataDir string) Config {
	oauthSecret := strings.TrimSpace(os.Getenv("OAUTH_CLIENT_SECRET"))
	if oauthSecret == "" {
		oauthSecret = strings.TrimSpace(os.Getenv("OAUTH_SECRET"))
	}
	issuer := strings.TrimSpace(os.Getenv("OAUTH_ISSUER"))
	if issuer == "" {
		issuer = "https://auth.wimotek.com"
	}
	clientID := strings.TrimSpace(os.Getenv("OAUTH_CLIENT_ID"))
	if clientID == "" {
		clientID = "wimotek_c41ac24274c6"
	}
	redirectURI := strings.TrimSpace(os.Getenv("OAUTH_REDIRECT_URI"))
	if redirectURI == "" {
		redirectURI = "https://wimotek.com/auth/callback"
	}
	loginMode := strings.ToLower(strings.TrimSpace(os.Getenv("OAUTH_LOGIN_MODE")))
	if loginMode != "direct_redirect" && loginMode != "local_button" {
		if oauthSecret != "" {
			loginMode = "direct_redirect"
		} else {
			loginMode = "local_button"
		}
	}

	return Config{
		Initialized:              false,
		IssuerURL:                "https://u.wimotek.com",
		AdminPath:                "/admin",
		AllowRegistration:        false,
		RequireEmailVerification: true,
		RootRedirectEnabled:      false,
		RootRedirectURL:          "https://wimotek.com",
		TrustedDeviceDays:        14,
		AuditRetentionDays:       30,
		AuditMaxRows:             50000,
		BackupRetentionCount:     14,
		SessionSecret:            randomHex(32),
		SEOIndexNowKey:           randomHex(16),
		Database: DatabaseConfig{
			Driver: "sqlite3",
			DSN:    filepath.Join(dataDir, "wimotek_url.db"),
		},
		OAuth: OAuthConfig{
			Enabled:      oauthSecret != "",
			AutoRedirect: loginMode == "direct_redirect",
			LoginMode:    loginMode,
			IssuerURL:    issuer,
			ClientID:     clientID,
			RedirectURI:  redirectURI,
			AppName:      "Shorten Your URL",
		},
		AntiBot: AntiBotConfig{
			Mode:               "builtin",
			LoginMaxAttempts:   5,
			LoginWindowMinutes: 15,
			RedirectRatePerMin: 120,
		},
		HealthCheck: HealthCheckConfig{
			Enabled:           true,
			AutoCheckOnCreate: true,
			TimeoutSeconds:    5,
		},
		TierPolicies:        DefaultTierPolicies(),
		Interstitial:        DefaultInterstitialConfig(),
		InvalidInterstitial: DefaultInvalidInterstitialConfig(),
		CronTasks:           DefaultCronTasks(),
	}
}

func (m *Manager) Load() (Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	dataDir := filepath.Dir(m.configPath)
	raw, err := os.ReadFile(m.configPath)
	if errors.Is(err, os.ErrNotExist) {
		m.current = DefaultConfig(dataDir)
		return m.current, nil
	}
	if err != nil {
		return Config{}, err
	}

	cfg := DefaultConfig(dataDir)
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return Config{}, err
	}
	if cfg.SessionSecret == "" {
		cfg.SessionSecret = randomHex(32)
	}
	if cfg.AdminPath == "" {
		cfg.AdminPath = "/admin"
	}
	if cfg.OAuth.IssuerURL == "" {
		cfg.OAuth.IssuerURL = "https://auth.wimotek.com"
	}
	if cfg.OAuth.ClientID == "" {
		cfg.OAuth.ClientID = "wimotek_c41ac24274c6"
	}
	if cfg.OAuth.RedirectURI == "" {
		cfg.OAuth.RedirectURI = "https://wimotek.com/auth/callback"
	}
	if cfg.OAuth.LoginMode != "direct_redirect" && cfg.OAuth.LoginMode != "local_button" {
		if cfg.OAuth.AutoRedirect {
			cfg.OAuth.LoginMode = "direct_redirect"
		} else {
			cfg.OAuth.LoginMode = "local_button"
		}
	}
	cfg.OAuth.AutoRedirect = cfg.OAuth.LoginMode == "direct_redirect"
	if cfg.AntiBot.Mode == "" {
		cfg.AntiBot.Mode = "builtin"
	}
	if cfg.AntiBot.LoginMaxAttempts <= 0 {
		cfg.AntiBot.LoginMaxAttempts = 5
	}
	if cfg.AntiBot.LoginWindowMinutes <= 0 {
		cfg.AntiBot.LoginWindowMinutes = 15
	}
	if cfg.AntiBot.RedirectRatePerMin <= 0 {
		cfg.AntiBot.RedirectRatePerMin = 120
	}
	if cfg.HealthCheck.TimeoutSeconds < 2 || cfg.HealthCheck.TimeoutSeconds > 15 {
		cfg.HealthCheck.TimeoutSeconds = 5
	}
	if len(cfg.TierPolicies) == 0 {
		cfg.TierPolicies = DefaultTierPolicies()
	}
	if cfg.Interstitial.Preset == "" {
		cfg.Interstitial = DefaultInterstitialConfig()
	}
	if cfg.InvalidInterstitial.Preset == "" {
		cfg.InvalidInterstitial = DefaultInvalidInterstitialConfig()
	}
	if len(cfg.CronTasks) == 0 {
		cfg.CronTasks = DefaultCronTasks()
	} else {
		existingKeys := make(map[string]bool, len(cfg.CronTasks))
		for _, t := range cfg.CronTasks {
			existingKeys[t.Key] = true
		}
		for _, def := range DefaultCronTasks() {
			if !existingKeys[def.Key] {
				cfg.CronTasks = append(cfg.CronTasks, def)
			}
		}
	}
	if _, err := os.Stat(m.lockPath); err == nil {
		cfg.Initialized = true
	}
	// Email verification is always enabled by default for registration & email changes.
	cfg.RequireEmailVerification = true
	m.current = cfg
	return m.current, nil
}

func (m *Manager) Get() Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.current
}

func (m *Manager) IsLocked() bool {
	_, err := os.Stat(m.lockPath)
	return err == nil
}

func (m *Manager) Save(cfg Config) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	payload, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmpPath := m.configPath + ".tmp"
	if err := os.WriteFile(tmpPath, payload, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, m.configPath); err != nil {
		return err
	}
	m.current = cfg
	return nil
}

func (m *Manager) LockSetup() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := os.WriteFile(m.lockPath, []byte("locked\n"), 0o400); err != nil {
		return err
	}
	m.current.Initialized = true
	return nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
