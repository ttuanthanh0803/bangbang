package economy

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/bangbang/server-go/internal/clock"
)

const (
	diagnosticLogMaxBytes = 5 * 1024 * 1024
	diagnosticLogBackups  = 2
	diagnosticLogRelPath  = "data/packet_log/diagnostic.log"
)

// DiagnosticLogStatus mirrors server_logging.py::status().
type DiagnosticLogStatus struct {
	Enabled  bool   `json:"enabled"`
	Level    string `json:"level"`
	Location string `json:"location"`
	MaxBytes int64  `json:"max_bytes"`
	Backups  int    `json:"backups"`
}

// DiagnosticLogger manages an optional rotating diagnostic log file toggled by the local admin.
type DiagnosticLogger struct {
	mu       sync.Mutex
	dir      string
	clk      clock.Clock
	file     *os.File
	size     int64
	enabled  bool
	maxBytes int64
	backups  int
}

// NewDiagnosticLogger creates a DiagnosticLogger writing under dir/diagnostic.log (disabled by default).
func NewDiagnosticLogger(dir string, clk clock.Clock) *DiagnosticLogger {
	if clk == nil {
		clk = clock.NewReal()
	}
	if dir == "" {
		dir = filepath.Join("data", "packet_log")
	}
	return &DiagnosticLogger{
		dir:      dir,
		clk:      clk,
		maxBytes: diagnosticLogMaxBytes,
		backups:  diagnosticLogBackups,
	}
}

// DefaultDiagnosticLogger is the process-wide diagnostic logger instance.
var DefaultDiagnosticLogger = NewDiagnosticLogger(filepath.Join("data", "packet_log"), nil)

// SetDir updates the target directory (closes any open file first). Intended for tests/startup config.
func (l *DiagnosticLogger) SetDir(dir string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
		l.enabled = false
		l.size = 0
	}
	if dir == "" {
		return errors.New("log directory is required")
	}
	l.dir = dir
	return nil
}

// Status returns the current diagnostic file logging status.
func (l *DiagnosticLogger) Status() DiagnosticLogStatus {
	l.mu.Lock()
	defer l.mu.Unlock()
	return DiagnosticLogStatus{
		Enabled:  l.enabled,
		Level:    "INFO",
		Location: diagnosticLogRelPath,
		MaxBytes: l.maxBytes,
		Backups:  l.backups,
	}
}

// SetEnabled enables or disables rotating diagnostic file logging.
func (l *DiagnosticLogger) SetEnabled(enabled bool) (DiagnosticLogStatus, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if enabled && !l.enabled {
		if err := os.MkdirAll(l.dir, 0o755); err != nil {
			return DiagnosticLogStatus{}, err
		}
		logPath := filepath.Join(l.dir, "diagnostic.log")
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return DiagnosticLogStatus{}, err
		}
		info, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return DiagnosticLogStatus{}, err
		}
		l.file = f
		l.size = info.Size()
		l.enabled = true
		_ = l.writeLocked("INFO", "Diagnostic file logging enabled")
	} else if !enabled && l.enabled {
		if l.file != nil {
			_ = l.file.Close()
			l.file = nil
		}
		l.enabled = false
		l.size = 0
	}
	return DiagnosticLogStatus{
		Enabled:  l.enabled,
		Level:    "INFO",
		Location: diagnosticLogRelPath,
		MaxBytes: l.maxBytes,
		Backups:  l.backups,
	}, nil
}

// LogInfo writes an INFO line to the diagnostic log if enabled, rotating at maxBytes.
func (l *DiagnosticLogger) LogInfo(msg string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.enabled || l.file == nil {
		return nil
	}
	return l.writeLocked("INFO", msg)
}

func (l *DiagnosticLogger) writeLocked(level, msg string) error {
	if l.file == nil {
		return nil
	}
	line := fmt.Sprintf("%s [%s] %s\n", l.clk.Now().UTC().Format("2006-01-02 15:04:05,000"), level, msg)
	if l.size+int64(len(line)) > l.maxBytes && l.size > 0 {
		if err := l.rotateLocked(); err != nil {
			return err
		}
	}
	n, err := l.file.WriteString(line)
	l.size += int64(n)
	return err
}

func (l *DiagnosticLogger) rotateLocked() error {
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
	base := filepath.Join(l.dir, "diagnostic.log")
	for i := l.backups - 1; i >= 1; i-- {
		src := fmt.Sprintf("%s.%d", base, i)
		dst := fmt.Sprintf("%s.%d", base, i+1)
		if _, err := os.Stat(src); err == nil {
			_ = os.Rename(src, dst)
		}
	}
	if _, err := os.Stat(base); err == nil {
		_ = os.Rename(base, base+".1")
	}
	f, err := os.OpenFile(base, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		l.enabled = false
		return err
	}
	l.file = f
	l.size = 0
	return nil
}
