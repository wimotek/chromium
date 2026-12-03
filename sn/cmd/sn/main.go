package main

import (
	"context"
	"crypto/tls"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/sn-platform/sn/internal/api"
	"github.com/sn-platform/sn/internal/config"
	"github.com/sn-platform/sn/web"
)

var BuildCommit = "dev"

func main() {
	dataDir := envOr("SN_DATA_DIR", "/data")
	httpAddr := envOr("SN_HTTP_ADDR", ":8080")
	httpsAddr := envOr("SN_HTTPS_ADDR", ":8443")

	if err := os.MkdirAll(filepath.Join(dataDir, "backups"), 0o750); err != nil {
		log.Fatalf("[sn] failed to prepare data directory %s: %v", dataDir, err)
	}

	store := config.NewManager(dataDir)
	srv, err := api.NewServer(store, web.SPAHandler(), BuildCommit)
	if err != nil {
		log.Fatalf("[sn] server init failed: %v", err)
	}
	defer srv.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go srv.StartScheduler(ctx)

	httpServer := &http.Server{
		Addr:              httpAddr,
		Handler:           srv.Router(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	var httpsServer *http.Server
	certFile := os.Getenv("SN_TLS_CERT")
	keyFile := os.Getenv("SN_TLS_KEY")
	if certFile != "" && keyFile != "" {
		httpsServer = &http.Server{
			Addr:              httpsAddr,
			Handler:           srv.Router(),
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       30 * time.Second,
			WriteTimeout:      30 * time.Second,
			IdleTimeout:       120 * time.Second,
			TLSConfig: &tls.Config{
				MinVersion: tls.VersionTLS12,
			},
		}
		go func() {
			log.Printf("[sn] HTTPS listening on %s (commit=%s)", httpsAddr, BuildCommit)
			if err := httpsServer.ListenAndServeTLS(certFile, keyFile); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("[sn] HTTPS listener stopped: %v", err)
			}
		}()
	}

	go func() {
		log.Printf("[sn] HTTP listening on %s (data=%s, initialized=%v)", httpAddr, dataDir, store.IsInitialized())
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("[sn] HTTP server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("[sn] shutting down gracefully...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_ = httpServer.Shutdown(shutdownCtx)
	if httpsServer != nil {
		_ = httpsServer.Shutdown(shutdownCtx)
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
