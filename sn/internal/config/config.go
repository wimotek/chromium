package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

type OAuthConfig struct {
	WimotekEnabled    bool   `json:"wimotekEnabled"`
	IssuerURL         string `json:"issuerUrl"`
	ClientID          string `json:"clientId"`
	ClientSecret      string `json:"clientSecret,omitempty"`
	RedirectURI       string `json:"redirectUri"`
	Scopes            string `json:"scopes"`
	AutoProvisionRole string `json:"autoProvisionRole"`
}

type Config struct {
	Initialized           bool        `json:"initialized"`
	SiteName              string      `json:"siteName"`
	IssuerURL             string      `json:"issuerUrl"`
	DBDriver              string      `json:"dbDriver"` // sqlite3 | mysql
	DBDSN                 string      `json:"dbDsn"`
	DBBackupRetentionDays int         `json:"dbBackupRetentionDays"`
	CacheMode             string      `json:"cacheMode"` // redis | sql_cache
	RedisURL              string      `json:"redisUrl,omitempty"`
	AllowRegistration     bool        `json:"allowRegistration"`
	AuditMaxRows          int         `json:"auditMaxRows"`
	AuditMaxDays          int         `json:"auditMaxDays"`
	RateLimitMaxReq       int         `json:"rateLimitMaxReq"`
	RateLimitWindowSec    int         `json:"rateLimitWindowSec"`
	RiskRegionThreshold   int         `json:"riskRegionThreshold"`
	RiskDeviceThreshold   int         `json:"riskDeviceThreshold"`
	SessionSecret         string      `json:"sessionSecret"`
	CodeHMACKey           string      `json:"codeHmacKey"`
	OAuth                 OAuthConfig `json:"oauth"`
}

type Manager struct {
	mu       sync.RWMutex
	dataDir  string
	cfgPath  string
	lockPath string
	cfg      Config
}

func NewManager(dataDir string) *Manager {
	m := &Manager{
		dataDir:  dataDir,
		cfgPath:  filepath.Join(dataDir, "config.json"),
		lockPath: filepath.Join(dataDir, ".initialized.lock"),
	}
	m.cfg = m.defaultConfig()
	_ = m.load()
	return m
}

func (m *Manager) defaultConfig() Config {
	return Config{
		Initialized:           false,
		SiteName:              "SN Anti-Counterfeit Platform",
		IssuerURL:             "https://localhost:8443",
		DBDriver:              "sqlite3",
		DBDSN:                 filepath.Join(m.dataDir, "sn.db"),
		DBBackupRetentionDays: 14,
		CacheMode:             "sql_cache",
		AllowRegistration:     false,
		AuditMaxRows:          50000,
		AuditMaxDays:          90,
		RateLimitMaxReq:       30,
		RateLimitWindowSec:    60,
		RiskRegionThreshold:   2,
		RiskDeviceThreshold:   4,
		SessionSecret:         randomHex(32),
		CodeHMACKey:           randomHex(32),
		OAuth: OAuthConfig{
			WimotekEnabled:    false,
			IssuerURL:         "https://auth.wimotek.com",
			Scopes:            "openid profile email",
			AutoProvisionRole: "viewer",
		},
	}
}

func (m *Manager) DataDir() string {
	return m.dataDir
}

func (m *Manager) IsInitialized() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !m.cfg.Initialized {
		return false
	}
	_, err := os.Stat(m.lockPath)
	return err == nil
}

func (m *Manager) Get() Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg
}

func (m *Manager) load() error {
	raw, err := os.ReadFile(m.cfgPath)
	if err != nil {
		return err
	}
	var loaded Config
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return err
	}
	if loaded.SessionSecret == "" {
		loaded.SessionSecret = randomHex(32)
	}
	if loaded.CodeHMACKey == "" {
		loaded.CodeHMACKey = randomHex(32)
	}
	m.mu.Lock()
	m.cfg = loaded
	m.mu.Unlock()
	return nil
}

// CompleteSetup atomically persists initial setup config and writes .initialized.lock
// to prevent re-installation attacks.
func (m *Manager) CompleteSetup(next Config) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err := os.Stat(m.lockPath); err == nil {
		return errors.New("system is already initialized and locked")
	}

	if next.SessionSecret == "" {
		next.SessionSecret = m.cfg.SessionSecret
	}
	if next.CodeHMACKey == "" {
		next.CodeHMACKey = m.cfg.CodeHMACKey
	}
	next.Initialized = true

	if err := m.writeAtomicLocked(next); err != nil {
		return err
	}
	if err := os.WriteFile(m.lockPath, []byte("LOCKED\n"), 0o600); err != nil {
		return err
	}
	m.cfg = next
	return nil
}

func (m *Manager) Update(fn func(*Config)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.cfg
	fn(&next)
	if err := m.writeAtomicLocked(next); err != nil {
		return err
	}
	m.cfg = next
	return nil
}

func (m *Manager) writeAtomicLocked(cfg Config) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.cfgPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.cfgPath)
}

func randomHex(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
