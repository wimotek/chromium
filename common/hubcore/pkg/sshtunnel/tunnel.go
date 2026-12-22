package sshtunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

// TunnelConfig configures a native pure-Go SSH local port-forwarding tunnel.
type TunnelConfig struct {
	Host            string
	Port            int
	Username        string
	Password        string
	PrivateKeyPath  string
	LocalBindAddr   string // defaults to 127.0.0.1
	LocalBindPort   int
	RemoteTarget    string // defaults to 127.0.0.1
	RemoteCDPPort   int
	ConnectTimeout  time.Duration
	KeepalivePeriod time.Duration
}

// SshTunnelSession manages a single native SSH TCP local port-forwarder without external ssh binaries.
type SshTunnelSession struct {
	cfg      TunnelConfig
	mu       sync.Mutex
	client   *ssh.Client
	listener net.Listener
	cancel   context.CancelFunc
	active   atomic.Bool
}

// NewSession constructs a new SSH tunnel session from cfg.
func NewSession(cfg TunnelConfig) *SshTunnelSession {
	if cfg.Port <= 0 {
		cfg.Port = 22
	}
	if cfg.LocalBindAddr == "" {
		cfg.LocalBindAddr = "127.0.0.1"
	}
	if cfg.RemoteTarget == "" {
		cfg.RemoteTarget = "127.0.0.1"
	}
	if cfg.RemoteCDPPort <= 0 {
		cfg.RemoteCDPPort = 9222
	}
	if cfg.ConnectTimeout <= 0 {
		cfg.ConnectTimeout = 10 * time.Second
	}
	if cfg.KeepalivePeriod <= 0 {
		cfg.KeepalivePeriod = 20 * time.Second
	}
	return &SshTunnelSession{cfg: cfg}
}

// Start dials the remote SSH server and begins forwarding LocalBindPort -> RemoteTarget:RemoteCDPPort.
func (s *SshTunnelSession) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.active.Load() {
		return nil
	}
	if strings.TrimSpace(s.cfg.Host) == "" {
		return errors.New("ssh host is required")
	}
	if s.cfg.LocalBindPort <= 0 {
		return errors.New("local_bind_port is required")
	}

	var authMethods []ssh.AuthMethod
	if strings.TrimSpace(s.cfg.PrivateKeyPath) != "" {
		pemBytes, err := os.ReadFile(s.cfg.PrivateKeyPath)
		if err != nil {
			return fmt.Errorf("read ssh private key: %w", err)
		}
		var signer ssh.Signer
		if s.cfg.Password != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(pemBytes, []byte(s.cfg.Password))
		}
		if signer == nil {
			signer, err = ssh.ParsePrivateKey(pemBytes)
		}
		if err != nil {
			return fmt.Errorf("parse ssh private key: %w", err)
		}
		authMethods = append(authMethods, ssh.PublicKeys(signer))
	}
	if s.cfg.Password != "" {
		authMethods = append(authMethods, ssh.Password(s.cfg.Password))
		authMethods = append(authMethods, ssh.KeyboardInteractive(func(user, instruction string, questions []string, echos []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range questions {
				answers[i] = s.cfg.Password
			}
			return answers, nil
		}))
	}
	if len(authMethods) == 0 {
		return errors.New("no ssh authentication method provided (key or password required)")
	}

	user := strings.TrimSpace(s.cfg.Username)
	if user == "" {
		user = "root"
	}

	sshCfg := &ssh.ClientConfig{
		User:            user,
		Auth:            authMethods,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), // Match legacy StrictHostKeyChecking=no for dynamic cluster nodes
		Timeout:         s.cfg.ConnectTimeout,
	}

	sshAddr := net.JoinHostPort(strings.Trim(s.cfg.Host, "[]"), fmt.Sprintf("%d", s.cfg.Port))
	client, err := ssh.Dial("tcp", sshAddr, sshCfg)
	if err != nil {
		return fmt.Errorf("ssh dial %s: %w", sshAddr, err)
	}

	localAddr := net.JoinHostPort(s.cfg.LocalBindAddr, fmt.Sprintf("%d", s.cfg.LocalBindPort))
	listener, err := net.Listen("tcp", localAddr)
	if err != nil {
		_ = client.Close()
		return fmt.Errorf("listen %s: %w", localAddr, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	s.client = client
	s.listener = listener
	s.cancel = cancel
	s.active.Store(true)

	go s.acceptLoop(ctx, client, listener)
	go s.keepaliveLoop(ctx, client)

	return nil
}

func (s *SshTunnelSession) acceptLoop(ctx context.Context, client *ssh.Client, listener net.Listener) {
	defer func() {
		s.Stop()
	}()

	remoteAddr := net.JoinHostPort(s.cfg.RemoteTarget, fmt.Sprintf("%d", s.cfg.RemoteCDPPort))
	for {
		localConn, err := listener.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				return
			default:
				return
			}
		}
		go func(lc net.Conn) {
			defer lc.Close()
			remoteConn, dialErr := client.Dial("tcp", remoteAddr)
			if dialErr != nil {
				return
			}
			defer remoteConn.Close()

			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				_, _ = io.Copy(remoteConn, lc)
			}()
			go func() {
				defer wg.Done()
				_, _ = io.Copy(lc, remoteConn)
			}()
			wg.Wait()
		}(localConn)
	}
}

func (s *SshTunnelSession) keepaliveLoop(ctx context.Context, client *ssh.Client) {
	ticker := time.NewTicker(s.cfg.KeepalivePeriod)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _, err := client.SendRequest("keepalive@wimotek.local", true, nil)
			if err != nil {
				s.Stop()
				return
			}
		}
	}
}

// IsActive returns true while the SSH session and local TCP listener are alive.
func (s *SshTunnelSession) IsActive() bool {
	return s.active.Load()
}

// Stop tears down the local listener and underlying SSH connection.
func (s *SshTunnelSession) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.active.Swap(false) {
		return
	}
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	if s.listener != nil {
		_ = s.listener.Close()
		s.listener = nil
	}
	if s.client != nil {
		_ = s.client.Close()
		s.client = nil
	}
}
