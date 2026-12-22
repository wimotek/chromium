package chromiumsync

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// AuditEntry represents a structured node/security event stored in JSONL audit logs.
type AuditEntry struct {
	Timestamp string         `json:"timestamp"`
	Event     string         `json:"event"`
	NodeID    int64          `json:"node_id,omitempty"`
	NodeUUID  string         `json:"node_uuid,omitempty"`
	IP        string         `json:"ip,omitempty"`
	Status    string         `json:"status,omitempty"`
	Message   string         `json:"message,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
}

// AuditLogger provides concurrency-safe append, bounded rotation, and reverse-chronological reads.
type AuditLogger struct {
	mu       sync.Mutex
	filePath string
	maxLines int
}

// NewAuditLogger creates a JSONL audit logger with automatic line cap rotation.
func NewAuditLogger(filePath string, maxLines int) *AuditLogger {
	if maxLines <= 0 {
		maxLines = 2000
	}
	return &AuditLogger{
		filePath: filePath,
		maxLines: maxLines,
	}
}

// Log appends an audit entry to the JSONL file.
func (a *AuditLogger) Log(entry AuditEntry) {
	if entry.Timestamp == "" {
		entry.Timestamp = time.Now().Format("2006-01-02 15:04:05")
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	_ = os.MkdirAll(filepath.Dir(a.filePath), 0o755)
	f, err := os.OpenFile(a.filePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		return
	}
	_, _ = f.Write(append(raw, '\n'))
	_ = f.Close()

	// Rotate lazily when file exceeds ~512KB
	if info, err := os.Stat(a.filePath); err == nil && info.Size() > 512*1024 {
		a.trimLocked()
	}
}

func (a *AuditLogger) trimLocked() {
	lines := a.readAllLinesLocked()
	if len(lines) <= a.maxLines {
		return
	}
	keep := lines[len(lines)-a.maxLines:]
	tmp := a.filePath + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640)
	if err != nil {
		return
	}
	for _, line := range keep {
		_, _ = f.WriteString(line + "\n")
	}
	_ = f.Close()
	_ = os.Rename(tmp, a.filePath)
}

func (a *AuditLogger) readAllLinesLocked() []string {
	f, err := os.Open(a.filePath)
	if err != nil {
		return nil
	}
	defer f.Close()

	var lines []string
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		if text := scanner.Text(); text != "" {
			lines = append(lines, text)
		}
	}
	return lines
}

// ReadRecent returns up to limit entries in reverse chronological order (newest first).
func (a *AuditLogger) ReadRecent(limit int) []AuditEntry {
	if limit <= 0 {
		limit = 200
	}
	a.mu.Lock()
	lines := a.readAllLinesLocked()
	a.mu.Unlock()

	start := 0
	if len(lines) > limit {
		start = len(lines) - limit
	}
	out := make([]AuditEntry, 0, len(lines)-start)
	for i := len(lines) - 1; i >= start; i-- {
		var entry AuditEntry
		if err := json.Unmarshal([]byte(lines[i]), &entry); err == nil {
			out = append(out, entry)
		}
	}
	return out
}

// Clear truncates the audit log file.
func (a *AuditLogger) Clear() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return os.WriteFile(a.filePath, []byte{}, 0o640)
}
