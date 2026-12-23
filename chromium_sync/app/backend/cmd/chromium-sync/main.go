package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/wimotek/chromium-sync-hub/internal/api"
	"github.com/wimotek/chromium-sync-hub/internal/config"
	"github.com/wimotek/chromium-sync-hub/internal/notify"
	"github.com/wimotek/chromium-sync-hub/internal/store"
	"github.com/wimotek/chromium-sync-hub/internal/syncer"
	"github.com/wimotek/chromium-sync-hub/internal/traffic"
	"github.com/wimotek/chromium-sync-hub/internal/tunnel"
	"github.com/wimotek/chromium-sync-hub/webui"
	"github.com/wimotek/hubcore/pkg/cache"
	"github.com/wimotek/hubcore/pkg/chromiumsync"
	"github.com/wimotek/hubcore/pkg/edgeagent"
	"github.com/wimotek/hubcore/pkg/hubnet"
)

const appVersion = "2.0.0-go"

func runSelfTest() int {
	if !edgeagent.IsPublicIP("8.8.8.8") || edgeagent.IsPublicIP("127.0.0.1") || edgeagent.IsPublicIP("100.64.0.1") {
		fmt.Fprintln(os.Stderr, "[SELF-TEST] edgeagent SSRF check failed")
		return 1
	}
	tm := edgeagent.NewSessionTicketManager("selftest-secret")
	tok, err := tm.Issue("test-node", 60)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[SELF-TEST] ticket issue failed: %v\n", err)
		return 1
	}
	if _, err := tm.VerifyForNode(tok, "test-node"); err != nil {
		fmt.Fprintf(os.Stderr, "[SELF-TEST] ticket verify failed: %v\n", err)
		return 1
	}
	merged := chromiumsync.SmartMergeCookies([]chromiumsync.Cookie{
		{"name": "k", "value": "v", "domain": ".example.com", "path": "/"},
	})
	if len(merged) != 1 {
		fmt.Fprintln(os.Stderr, "[SELF-TEST] cookie smart merge failed")
		return 1
	}
	fmt.Printf("[SELF-TEST] Wimotek Chromium Sync Hub %s (Go Native + hubcore, embedded_ui=%v) OK\n", appVersion, hubnet.HasEmbeddedIndex(webui.DistFS()))
	return 0
}

func runHealthcheck(port int, sslEnabled bool) int {
	scheme := "http"
	if sslEnabled {
		scheme = "https"
	}
	url := fmt.Sprintf("%s://127.0.0.1:%d/health", scheme, port)
	client := &http.Client{
		Timeout: 4 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
	}
	resp, err := client.Get(url)
	if err != nil {
		if scheme == "https" {
			resp2, err2 := client.Get(fmt.Sprintf("http://127.0.0.1:%d/health", port))
			if err2 == nil && resp2.StatusCode == http.StatusOK {
				_ = resp2.Body.Close()
				return 0
			}
		}
		fmt.Fprintf(os.Stderr, "[HEALTHCHECK] failed: %v\n", err)
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

func main() {
	selfTest := flag.Bool("self-test", false, "Run internal module self-tests and exit")
	healthcheck := flag.Bool("healthcheck", false, "Probe local /health endpoint and exit")
	showVersion := flag.Bool("version", false, "Print version and exit")
	exportFrontend := flag.String("export-frontend", "", "Extract embedded Vue 3 static files to directory for standalone Nginx/CDN deployment and exit")
	apiOnly := flag.Bool("api-only", false, "Run in separated API-only mode (disable embedded frontend and built-in TLS unless --ssl=true)")
	serveFrontendFlag := flag.Bool("serve-frontend", true, "Serve embedded Vue 3 frontend (set --serve-frontend=false for separated deployment)")
	frontendDirFlag := flag.String("frontend-dir", "", "Optional external frontend dist directory to override embedded Vue 3 SPA")
	hostFlag := flag.String("host", "", "Bind host override (default :: / HUB_HOST)")
	portFlag := flag.Int("port", 0, "Listen port override (default 8443 / HUB_PORT)")
	sslFlag := flag.Bool("ssl", true, "Explicitly enable or disable built-in TLS (--ssl=false for reverse proxy)")
	dataDirFlag := flag.String("data-dir", "", "Data directory override (default /data / DATA_DIR)")
	flag.Parse()

	visited := make(map[string]bool)
	flag.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})

	if *showVersion {
		fmt.Printf("wimotek-chromium-sync %s (go-native, all-in-one, embedded_ui=%v)\n", appVersion, hubnet.HasEmbeddedIndex(webui.DistFS()))
		os.Exit(0)
	}
	if *selfTest {
		os.Exit(runSelfTest())
	}
	if *exportFrontend != "" {
		n, err := hubnet.ExportEmbeddedFrontend(webui.DistFS(), *exportFrontend)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[Export] Failed to export embedded frontend: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("[Export] Extracted %d frontend assets to %s\n", n, *exportFrontend)
		os.Exit(0)
	}

	// Apply explicit CLI flag overrides onto process env before bootstrap and config.Load()
	if visited["data-dir"] && *dataDirFlag != "" {
		_ = os.Setenv("DATA_DIR", *dataDirFlag)
	}
	if visited["host"] && *hostFlag != "" {
		_ = os.Setenv("HUB_HOST", *hostFlag)
	}
	if visited["port"] && *portFlag > 0 {
		_ = os.Setenv("HUB_PORT", strconv.Itoa(*portFlag))
	}
	if visited["frontend-dir"] {
		_ = os.Setenv("FRONTEND_DIST_DIR", *frontendDirFlag)
	}
	if *apiOnly {
		_ = os.Setenv("HUB_SERVE_FRONTEND", "false")
	} else if visited["serve-frontend"] {
		_ = os.Setenv("HUB_SERVE_FRONTEND", strconv.FormatBool(*serveFrontendFlag))
	}
	if visited["ssl"] {
		_ = os.Setenv("ENABLE_SSL", strconv.FormatBool(*sslFlag))
	}

	dataDir, _, sslEnabled, sslCertPath, sslKeyPath, port := config.ResolveBootstrapEnv()
	if *healthcheck {
		os.Exit(runHealthcheck(port, sslEnabled))
	}

	// Zero-shell runtime bootstrap (replaces entrypoint.sh + gosu + openssl completely)
	if err := hubnet.BootstrapRuntime(hubnet.BootstrapOptions{
		DataDir:       dataDir,
		ExtraDataDirs: []string{filepath.Join(dataDir, "keys")},
		ServeTLS:      sslEnabled,
		CertsMountDir: "/certs",
		SSLOutDir:     filepath.Dir(sslCertPath),
		SSLCertPath:   sslCertPath,
		SSLKeyPath:    sslKeyPath,
		TargetUser:    "hubuser",
		DefaultUID:    1000,
		DefaultGID:    1000,
	}); err != nil {
		log.Fatalf("[Hub] Runtime bootstrap failed: %v", err)
	}

	cfg := config.Load()

	uiMode := "api-only (separated)"
	if cfg.ServeFrontend {
		if cfg.FrontendDistDir != "" {
			uiMode = "external-dir:" + cfg.FrontendDistDir
		} else if hubnet.HasEmbeddedIndex(webui.DistFS()) {
			uiMode = "embedded-spa"
		} else {
			uiMode = "embedded-empty (api fallback)"
		}
	}
	log.Printf("[Hub] Starting Wimotek Chromium Sync Hub %s (Go Native, ui=%s, tls=%v)", cfg.Version, uiMode, cfg.SSLEnabled)

	st, err := store.Open(cfg)
	if err != nil {
		log.Fatalf("[Hub] Database open failed: %v", err)
	}
	defer st.Close()

	keyPrefix := cfg.Bootstrap.RedisKeyPrefix
	if keyPrefix == "" {
		keyPrefix = "wmtk_sync:"
	}
	cfgSrc := "default"
	if cfg.Bootstrap.RedisURL != "" {
		cfgSrc = "bootstrap"
		if os.Getenv("REDIS_URL") != "" {
			cfgSrc = "env"
		}
	}
	cm, err := cache.NewManager(cache.Config{
		RedisURL:     cfg.Bootstrap.RedisURL,
		SQLitePath:   cfg.CacheSQLitePath,
		KeyPrefix:    keyPrefix,
		ConfigSource: cfgSrc,
	})
	if err != nil {
		log.Fatalf("[Hub] Cache manager init failed: %v", err)
	}
	defer cm.Close()

	auditLogger := chromiumsync.NewAuditLogger(cfg.AuditLogPath, 2000)
	notifySvc := notify.NewService(st)
	trafficSvc := traffic.NewService(st, cm)
	defer trafficSvc.Stop()

	tunnelMgr := tunnel.NewManager(cfg, st, trafficSvc, notifySvc, auditLogger)
	defer tunnelMgr.Stop()

	syncSvc := syncer.NewService(st, tunnelMgr, notifySvc)
	defer syncSvc.Stop()

	srv := api.NewServer(cfg, st, cm, trafficSvc, tunnelMgr, syncSvc, notifySvc, auditLogger)

	tunnelMgr.StartAllAutoTunnels()
	syncSvc.RescheduleAllPolicies()

	ln, boundAddr, err := hubnet.ListenDualStack(cfg.BindHost, cfg.Port)
	if err != nil {
		log.Fatalf("[Hub] Failed to bind %s:%d: %v", cfg.BindHost, cfg.Port, err)
	}

	httpServer := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		if cfg.SSLEnabled {
			if err := hubnet.EnsureSSLCertificates(cfg.SSLCertPath, cfg.SSLKeyPath); err != nil {
				log.Printf("[Hub] TLS certificate generation warning: %v; falling back to HTTP", err)
				log.Printf("[Hub] Listening on http://%s", boundAddr)
				if err := httpServer.Serve(ln); err != nil && err != http.ErrServerClosed {
					log.Fatalf("[Hub] HTTP serve error: %v", err)
				}
				return
			}
			log.Printf("[Hub] Listening on https://%s (TLS enabled)", boundAddr)
			if err := httpServer.ServeTLS(ln, cfg.SSLCertPath, cfg.SSLKeyPath); err != nil && err != http.ErrServerClosed {
				log.Fatalf("[Hub] HTTPS serve error: %v", err)
			}
		} else {
			log.Printf("[Hub] Listening on http://%s", boundAddr)
			if err := httpServer.Serve(ln); err != nil && err != http.ErrServerClosed {
				log.Fatalf("[Hub] HTTP serve error: %v", err)
			}
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	sig := <-sigCh
	log.Printf("[Hub] Received %v, shutting down gracefully...", sig)

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
}
