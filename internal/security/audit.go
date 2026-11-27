package security

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// AuditEntry records a single remote command execution locally on the user's machine.
type AuditEntry struct {
	Timestamp time.Time `json:"ts"`
	Channel   string    `json:"channel"`
	Actor     string    `json:"actor"`
	TermID    string    `json:"term_id"`
	Command   string    `json:"command"`
	Confirmed bool      `json:"confirmed"`
	Status    string    `json:"status"`
}

// AuditLogger appends local-only JSON-lines audit entries with 0600 permissions.
type AuditLogger struct {
	mu   sync.Mutex
	path string
}

// NewAuditLogger creates an AuditLogger writing to path (defaults to ~/.devcockpit/audit.log).
func NewAuditLogger(path string) (*AuditLogger, error) {
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		path = filepath.Join(home, ".devcockpit", "audit.log")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	return &AuditLogger{path: path}, nil
}

// Path returns the log file location.
func (l *AuditLogger) Path() string {
	return l.path
}

// Log writes one AuditEntry (with secrets redacted) to the local audit log.
func (l *AuditLogger) Log(entry AuditEntry) error {
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now().UTC()
	}
	entry.Command = RedactSecrets(entry.Command)
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	line = append(line, '\n')

	l.mu.Lock()
	defer l.mu.Unlock()
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(line)
	return err
}
