package hubnet

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// BootstrapOptions controls zero-shell startup: directory creation, /certs scanning,
// pure-Go ECDSA SAN self-signed TLS generation, and root privilege drop.
type BootstrapOptions struct {
	DataDir       string
	ExtraDataDirs []string
	ServeTLS      bool
	CertsMountDir string // e.g. "/certs"
	SSLOutDir     string // e.g. "/etc/ssl/app"
	SSLCertPath   string // e.g. "/etc/ssl/app/fullchain.pem"
	SSLKeyPath    string // e.g. "/etc/ssl/app/privkey.pem"
	TargetUser    string // e.g. "hubuser"
	DefaultUID    int    // e.g. 1000
	DefaultGID    int    // e.g. 1000
}

// BootstrapRuntime replaces shell entrypoint.sh completely inside the single Go binary:
// 1. Ensures /data (and subdirs) exist.
// 2. When ServeTLS is true, scans SSL_CERT_FILE/SSL_KEY_FILE -> /certs -> /data/certs,
//    safely copies them to SSLOutDir (never mutating host /certs), or generates a pure-Go SAN cert.
// 3. On Linux, if started as root (e.g. Docker container), chowns /data and SSLOutDir and drops
//    process privileges to TargetUser (UID/GID 1000) cleanly without gosu or bash.
func BootstrapRuntime(opts BootstrapOptions) error {
	if opts.DataDir == "" {
		opts.DataDir = "/data"
	}
	if opts.CertsMountDir == "" {
		opts.CertsMountDir = "/certs"
	}
	if opts.SSLOutDir == "" {
		opts.SSLOutDir = "/etc/ssl/app"
	}
	if opts.SSLCertPath == "" {
		opts.SSLCertPath = filepath.Join(opts.SSLOutDir, "fullchain.pem")
	}
	if opts.SSLKeyPath == "" {
		opts.SSLKeyPath = filepath.Join(opts.SSLOutDir, "privkey.pem")
	}
	if opts.TargetUser == "" {
		opts.TargetUser = "hubuser"
	}
	if opts.DefaultUID <= 0 {
		opts.DefaultUID = 1000
	}
	if opts.DefaultGID <= 0 {
		opts.DefaultGID = 1000
	}

	_ = os.MkdirAll(opts.DataDir, 0o755)
	for _, sub := range opts.ExtraDataDirs {
		if sub != "" {
			_ = os.MkdirAll(sub, 0o755)
		}
	}

	chownTargets := []string{opts.DataDir}

	if opts.ServeTLS {
		dataCertsDir := filepath.Join(opts.DataDir, "certs")
		_ = os.MkdirAll(dataCertsDir, 0o755)
		_ = os.MkdirAll(filepath.Dir(opts.SSLCertPath), 0o755)
		_ = os.MkdirAll(filepath.Dir(opts.SSLKeyPath), 0o755)

		if err := prepareRuntimeCerts(opts.CertsMountDir, dataCertsDir, opts.SSLCertPath, opts.SSLKeyPath); err != nil {
			log.Printf("[Bootstrap] TLS cert preparation warning: %v", err)
		}
		chownTargets = append(chownTargets, opts.SSLOutDir)
	}

	return dropPrivilegesIfRoot(opts.TargetUser, opts.DefaultUID, opts.DefaultGID, chownTargets...)
}

func prepareRuntimeCerts(certsDir, dataCertsDir, outCert, outKey string) error {
	certSrc, keySrc := scanCertPair(certsDir, os.Getenv("SSL_CERT_FILE"), os.Getenv("SSL_KEY_FILE"))
	if certSrc != "" && keySrc != "" {
		log.Printf("[SSL] Copying external certificate into runtime dir (host /certs untouched): cert=%s key=%s", certSrc, keySrc)
		if err := copyFileWithMode(certSrc, outCert, 0o644); err != nil {
			return err
		}
		return copyFileWithMode(keySrc, outKey, 0o600)
	}

	// Check existing output cert
	if nonEmptyFile(outCert) && nonEmptyFile(outKey) {
		return nil
	}

	// Fallback to /data/certs
	dataCert := filepath.Join(dataCertsDir, "fullchain.pem")
	dataKey := filepath.Join(dataCertsDir, "privkey.pem")
	if nonEmptyFile(dataCert) && nonEmptyFile(dataKey) {
		if err := copyFileWithMode(dataCert, outCert, 0o644); err != nil {
			return err
		}
		return copyFileWithMode(dataKey, outKey, 0o600)
	}

	// Pure-Go ECDSA P-256 SAN self-signed certificate (zero openssl dependency)
	log.Printf("[SSL] Generating pure-Go self-signed ECDSA certificate at %s", outCert)
	return EnsureSSLCertificates(outCert, outKey)
}

func scanCertPair(certsDir, envCert, envKey string) (string, string) {
	var certFile, keyFile string

	if envCert != "" && nonEmptyFile(envCert) {
		certFile = envCert
	} else {
		certPatterns := []string{
			"fullchain*.pem", "fullchain*.crt", "fullchain",
			"cert*.pem", "tls.crt", "*.crt", "*.pem",
		}
		for _, pat := range certPatterns {
			matches, _ := filepath.Glob(filepath.Join(certsDir, pat))
			for _, m := range matches {
				base := strings.ToLower(filepath.Base(m))
				if base == "privkey.pem" || base == "key.pem" || strings.Contains(base, "privkey") {
					continue
				}
				if nonEmptyFile(m) {
					certFile = m
					break
				}
			}
			if certFile != "" {
				break
			}
		}
	}

	if envKey != "" && nonEmptyFile(envKey) {
		keyFile = envKey
	} else {
		keyPatterns := []string{
			"privkey*.pem", "privkey*.key", "privkey",
			"key*.pem", "tls.key", "*.key",
		}
		for _, pat := range keyPatterns {
			matches, _ := filepath.Glob(filepath.Join(certsDir, pat))
			for _, m := range matches {
				if nonEmptyFile(m) {
					keyFile = m
					break
				}
			}
			if keyFile != "" {
				break
			}
		}
	}

	return certFile, keyFile
}

func nonEmptyFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir() && info.Size() > 0
}

func copyFileWithMode(src, dst string, mode os.FileMode) error {
	if filepath.Clean(src) == filepath.Clean(dst) {
		_ = os.Chmod(dst, mode)
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename %s -> %s: %w", tmp, dst, err)
	}
	return nil
}
