package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// BootstrapConfig persists runtime DB/Redis/SMTP/Hub settings initialized by SetupWizard.
type BootstrapConfig struct {
	SetupCompleted bool   `json:"setup_completed"`
	DBType         string `json:"db_type"`
	SQLitePath     string `json:"sqlite_path"`
	MySQLHost      string `json:"mysql_host"`
	MySQLPort      int    `json:"mysql_port"`
	MySQLUser      string `json:"mysql_user"`
	MySQLPassword  string `json:"mysql_password"`
	MySQLDatabase  string `json:"mysql_database"`
	RedisURL       string `json:"redis_url"`
	RedisKeyPrefix string `json:"redis_key_prefix"`
	JWTSecret      string `json:"jwt_secret"`
	HubPublicURL   string `json:"hub_public_url"`
}

// Config aggregates SaaS Hub runtime configuration from env vars and bootstrap.json.
type Config struct {
	DataDir             string
	BootstrapPath       string
	CacheSQLitePath     string
	GeoIPDatPath        string
	FrontendDistDir     string
	ServeFrontend       bool
	BindHost            string
	Port                int
	SSLEnabled          bool
	SSLCertPath         string
	SSLKeyPath          string
	PublicURL           string
	AllowPublicRegister bool
	AllowSelfRecharge   bool
	DefaultFeeBps       int
	WelcomeBonusUnits   int64
	AllowNonPublicProbe bool
	RateLimitPerMin     int
	MaxWSPerIP          int
	JWTSecret           string
	OAuthIssuer         string
	OAuthClientID       string
	OAuthClientSecret   string
	OAuthRedirectURI    string
	OAuthAllowRegister  bool
	RouterStrategy      string
	RouterFailThresh    int
	RouterCooldownSec   int
	RouterProbeTimeout  int
	RouterStickyTTLMin  int
	NotifyBaseURL       string
	NotifySendKey       string
	Version             string
	Bootstrap           BootstrapConfig
}

func envStr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func envInt64(key string, def int64) int64 {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	}
	return def
}

func envBool(key string, def bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	if v == "" {
		return def
	}
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ResolveBootstrapEnv reads minimal bootstrap env vars without creating directories or writing files.
func ResolveBootstrapEnv() (dataDir string, serveFrontend bool, sslEnabled bool, sslCertPath string, sslKeyPath string, port int) {
	dataDir = envStr("DATA_DIR", "/data")
	serveFrontend = envBool("HUB_SERVE_FRONTEND", true)
	sslEnabled = serveFrontend
	if strings.TrimSpace(os.Getenv("ENABLE_SSL")) != "" {
		sslEnabled = envBool("ENABLE_SSL", serveFrontend)
	}
	sslCertPath = envStr("SSL_CERT_PATH", "/etc/ssl/app/fullchain.pem")
	sslKeyPath = envStr("SSL_KEY_PATH", "/etc/ssl/app/privkey.pem")
	port = envInt("HUB_PORT", 8443)
	return
}

// Load reads environment defaults and merges persisted /data/bootstrap.json.
func Load() *Config {
	dataDir := envStr("DATA_DIR", "/data")
	_ = os.MkdirAll(dataDir, 0o755)

	serveFrontend := envBool("HUB_SERVE_FRONTEND", true)
	bindHost := envStr("HUB_HOST", envStr("HUB_BIND_HOST", "::"))
	sslEnabled := serveFrontend
	if strings.TrimSpace(os.Getenv("ENABLE_SSL")) != "" {
		sslEnabled = envBool("ENABLE_SSL", serveFrontend)
	}

	publicURL := envStr("HUB_PUBLIC_URL", "")
	if publicURL == "" {
		if pubHost := envStr("HUB_PUBLIC_HOST", ""); pubHost != "" {
			scheme := "https"
			if !sslEnabled {
				scheme = "http"
			}
			extPort := envStr("HUB_EXTERNAL_PORT", "")
			if extPort != "" && extPort != "443" && extPort != "80" {
				publicURL = scheme + "://" + pubHost + ":" + extPort
			} else {
				publicURL = scheme + "://" + pubHost
			}
		}
	}

	bootstrapPath := filepath.Join(dataDir, "bootstrap.json")
	cfg := &Config{
		DataDir:             dataDir,
		BootstrapPath:       bootstrapPath,
		CacheSQLitePath:     filepath.Join(dataDir, "cache.db"),
		GeoIPDatPath:        envStr("GEOIP_DAT_PATH", "/app/geoip.dat"),
		FrontendDistDir:     envStr("FRONTEND_DIST_DIR", ""),
		ServeFrontend:       serveFrontend,
		BindHost:            bindHost,
		Port:                envInt("HUB_PORT", 8443),
		SSLEnabled:          sslEnabled,
		SSLCertPath:         envStr("SSL_CERT_PATH", "/etc/ssl/app/fullchain.pem"),
		SSLKeyPath:          envStr("SSL_KEY_PATH", "/etc/ssl/app/privkey.pem"),
		PublicURL:           publicURL,
		AllowPublicRegister: envBool("SAAS_ALLOW_PUBLIC_REGISTER", true),
		AllowSelfRecharge:   envBool("SAAS_ALLOW_SELF_RECHARGE", true),
		DefaultFeeBps:       envInt("SAAS_PLATFORM_FEE_BPS", 2000),
		WelcomeBonusUnits:   envInt64("SAAS_WELCOME_BONUS_UNITS", 50000),
		AllowNonPublicProbe: envBool("EDGE_AGENT_ALLOW_NON_PUBLIC_PROBE", false),
		RateLimitPerMin:     envInt("HUB_RATE_LIMIT_PER_MIN", 360),
		MaxWSPerIP:          envInt("HUB_MAX_WS_PER_IP", 64),
		OAuthIssuer:         envStr("OAUTH_ISSUER", "https://auth.wimotek.com"),
		OAuthClientID:       envStr("OAUTH_CLIENT_ID", ""),
		OAuthClientSecret:   envStr("OAUTH_CLIENT_SECRET", ""),
		OAuthRedirectURI:    envStr("OAUTH_REDIRECT_URI", ""),
		OAuthAllowRegister:  envBool("ALLOW_NEW_USER_REGISTRATION", true),
		RouterStrategy:      envStr("ROUTER_DEFAULT_STRATEGY", "health_first"),
		RouterFailThresh:    envInt("ROUTER_FAILURE_THRESHOLD", 3),
		RouterCooldownSec:   envInt("ROUTER_OPEN_COOLDOWN_SEC", 30),
		RouterProbeTimeout:  envInt("ROUTER_PROBE_TIMEOUT_SEC", 3),
		RouterStickyTTLMin:  envInt("ROUTER_STICKY_TTL_MIN", 30),
		NotifyBaseURL:       strings.TrimRight(envStr("NOTIFY_BASE_URL", "https://ntfy.wimotek.com"), "/"),
		NotifySendKey:       envStr("NOTIFY_SENDKEY", ""),
		Version:             "2.1.0-saas-go",
		Bootstrap: BootstrapConfig{
			DBType:         envStr("DB_TYPE", "sqlite"),
			SQLitePath:     envStr("SQLITE_PATH", filepath.Join(dataDir, "saas.db")),
			MySQLHost:      envStr("MYSQL_HOST", "127.0.0.1"),
			MySQLPort:      envInt("MYSQL_PORT", 3306),
			MySQLUser:      envStr("MYSQL_USER", "root"),
			MySQLPassword:  envStr("MYSQL_PASSWORD", ""),
			MySQLDatabase:  envStr("MYSQL_DATABASE", "chromium_sync_saas"),
			RedisURL:       envStr("REDIS_URL", ""),
			RedisKeyPrefix: envStr("REDIS_KEY_PREFIX", "wmtk_saas:"),
		},
	}

	if raw, err := os.ReadFile(bootstrapPath); err == nil {
		var saved BootstrapConfig
		if json.Unmarshal(raw, &saved) == nil {
			if saved.DBType != "" {
				cfg.Bootstrap.DBType = saved.DBType
			}
			if saved.SQLitePath != "" {
				cfg.Bootstrap.SQLitePath = saved.SQLitePath
			}
			if saved.MySQLHost != "" {
				cfg.Bootstrap.MySQLHost = saved.MySQLHost
			}
			if saved.MySQLPort > 0 {
				cfg.Bootstrap.MySQLPort = saved.MySQLPort
			}
			if saved.MySQLUser != "" {
				cfg.Bootstrap.MySQLUser = saved.MySQLUser
			}
			if saved.MySQLPassword != "" {
				cfg.Bootstrap.MySQLPassword = saved.MySQLPassword
			}
			if saved.MySQLDatabase != "" {
				cfg.Bootstrap.MySQLDatabase = saved.MySQLDatabase
			}
			if saved.RedisURL != "" {
				cfg.Bootstrap.RedisURL = saved.RedisURL
			}
			if saved.RedisKeyPrefix != "" {
				cfg.Bootstrap.RedisKeyPrefix = saved.RedisKeyPrefix
			}
			if saved.JWTSecret != "" {
				cfg.Bootstrap.JWTSecret = saved.JWTSecret
			}
			if saved.HubPublicURL != "" && cfg.PublicURL == "" {
				cfg.PublicURL = saved.HubPublicURL
			}
			cfg.Bootstrap.SetupCompleted = saved.SetupCompleted
		}
	}

	if envSecret := envStr("JWT_SECRET", ""); envSecret != "" {
		cfg.JWTSecret = envSecret
	} else if cfg.Bootstrap.JWTSecret != "" {
		cfg.JWTSecret = cfg.Bootstrap.JWTSecret
	} else {
		cfg.JWTSecret = randomHex(32)
		cfg.Bootstrap.JWTSecret = cfg.JWTSecret
		_ = cfg.SaveBootstrap()
	}

	return cfg
}

// SaveBootstrap atomically persists bootstrap.json with 0600 permissions.
func (c *Config) SaveBootstrap() error {
	c.Bootstrap.JWTSecret = c.JWTSecret
	raw, err := json.MarshalIndent(c.Bootstrap, "", "  ")
	if err != nil {
		return err
	}
	tmp := c.BootstrapPath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.BootstrapPath)
}
