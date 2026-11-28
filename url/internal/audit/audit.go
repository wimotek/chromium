package audit

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/wimotek/url/internal/db"
)

type Entry struct {
	ID        string `json:"id"`
	Timestamp string `json:"timestamp"`
	Actor     string `json:"actor"`
	Action    string `json:"action"`
	Resource  string `json:"resource"`
	IP        string `json:"ip"`
	Region    string `json:"region"`
	Status    string `json:"status"`
	Detail    string `json:"detail"`
}

// Logger persists audit entries into SQL and maintains rolling JSONL log files
// bounded by retention days and maximum active row count.
// Writes are queued asynchronously via a bounded worker channel so HTTP handlers
// (including login) never block on SQLite write locks or disk I/O.
type Logger struct {
	mu            sync.Mutex
	sendMu        sync.RWMutex
	closed        bool
	store         *db.Store
	logDir        string
	retentionDays int
	maxRows       int
	queue         chan Entry
	done          chan struct{}
	closeOnce     sync.Once
}

func NewLogger(store *db.Store, logDir string, retentionDays, maxRows int) *Logger {
	if retentionDays < 1 {
		retentionDays = 30
	}
	if maxRows < 100 {
		maxRows = 50000
	}
	_ = os.MkdirAll(logDir, 0o750)
	l := &Logger{
		store:         store,
		logDir:        logDir,
		retentionDays: retentionDays,
		maxRows:       maxRows,
		queue:         make(chan Entry, 512),
		done:          make(chan struct{}),
	}
	go l.worker()
	return l
}

func (l *Logger) worker() {
	defer close(l.done)
	for entry := range l.queue {
		l.writeEntry(entry)
	}
}

func (l *Logger) writeEntry(entry Entry) {
	if l.store != nil && l.store.DB() != nil {
		_ = l.store.WithWriteLock(func(conn *sql.DB) error {
			_, err := conn.Exec(
				`INSERT INTO audit_logs (id, actor, action, resource, ip, region, status, detail) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				entry.ID, entry.Actor, entry.Action, entry.Resource, entry.IP, entry.Region, entry.Status, entry.Detail,
			)
			return err
		})
	}

	l.mu.Lock()
	dayFile := filepath.Join(l.logDir, fmt.Sprintf("audit-%s.jsonl", time.Now().UTC().Format("2006-01-02")))
	if f, err := os.OpenFile(dayFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		if line, err := json.Marshal(entry); err == nil {
			_, _ = f.Write(append(line, '\n'))
		}
		_ = f.Close()
	}
	l.mu.Unlock()
}

// Close flushes pending queued audit entries gracefully during server shutdown.
func (l *Logger) Close() {
	l.closeOnce.Do(func() {
		l.sendMu.Lock()
		l.closed = true
		close(l.queue)
		l.sendMu.Unlock()
		<-l.done
	})
}

func (l *Logger) Record(actor, action, resource, ip, region, status, detail string) {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	entry := Entry{
		ID:        "aud_" + hex.EncodeToString(b),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Actor:     actor,
		Action:    action,
		Resource:  resource,
		IP:        ip,
		Region:    region,
		Status:    status,
		Detail:    detail,
	}

	l.sendMu.RLock()
	if !l.closed {
		select {
		case l.queue <- entry:
		default:
			// Channel saturated under extreme burst: drop rather than blocking HTTP requests
		}
	}
	l.sendMu.RUnlock()
}

// RotateAndPrune removes expired JSONL archives and trims SQL audit table beyond retention policy.
func (l *Logger) RotateAndPrune() error {
	l.mu.Lock()
	entries, err := os.ReadDir(l.logDir)
	if err == nil {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() > entries[j].Name() })
		for idx, e := range entries {
			if idx >= l.retentionDays && !e.IsDir() {
				_ = os.Remove(filepath.Join(l.logDir, e.Name()))
			}
		}
	}
	l.mu.Unlock()

	if l.store != nil && l.store.DB() != nil {
		cutoff := time.Now().UTC().AddDate(0, 0, -l.retentionDays)
		return l.store.WithWriteLock(func(conn *sql.DB) error {
			_, err := conn.Exec(`DELETE FROM audit_logs WHERE created_at < ?`, cutoff)
			return err
		})
	}
	return nil
}
