package process

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// PIDMeta holds additional identity information for a PID to avoid PID reuse issues.
// StartUnix is the process start time in Unix seconds (UTC/local agnostic for equality checks).
type PIDMeta struct {
	StartUnix int64 `json:"start_unix"`
}

// WritePIDFile records a running process, so that it can be recovered after
// provisr itself was restarted.
func WritePIDFile(path string, pid int, spec Spec, startedAt time.Time) error {
	specJSON, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	metaJSON, err := json.Marshal(PIDMeta{StartUnix: startedAt.Unix()})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	body := strconv.Itoa(pid) + "\n" + string(specJSON) + "\n" + string(metaJSON)
	return os.WriteFile(path, []byte(body), 0o600)
}

// RemovePIDFile removes the record of an ended process. A file that stays
// behind does no harm: recovery compares the start time.
func RemovePIDFile(path string) {
	if path == "" {
		return
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		slog.Warn("Failed to remove PID file", "file", path, "error", err)
	}
}

// ReadPIDFile reads the three-line PID file written by WritePIDFile:
// PID, JSON-encoded Spec, and JSON-encoded PIDMeta.
func ReadPIDFile(path string) (int, *Spec, *PIDMeta, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, nil, nil, err
	}
	content := strings.ReplaceAll(string(b), "\r\n", "\n")
	lines := strings.Split(strings.TrimSpace(content), "\n")
	if len(lines) != 3 {
		return 0, nil, nil, fmt.Errorf("invalid PID file %q: expected 3 lines, got %d", path, len(lines))
	}
	first := lines[0]
	pidStr := strings.TrimSpace(first)
	pid, err := strconv.Atoi(pidStr)
	if err != nil {
		return 0, nil, nil, err
	}

	// Validate PID is in reasonable range
	if pid <= 0 {
		return 0, nil, nil, fmt.Errorf("invalid PID %d: must be positive", pid)
	}
	if pid > 4194304 { // Linux default max PID
		return 0, nil, nil, fmt.Errorf("invalid PID %d: exceeds maximum", pid)
	}
	var spec Spec
	if err := json.Unmarshal([]byte(strings.TrimSpace(lines[1])), &spec); err != nil {
		return 0, nil, nil, fmt.Errorf("malformed spec in PID file %q: %w", path, err)
	}
	var meta PIDMeta
	if err := json.Unmarshal([]byte(strings.TrimSpace(lines[2])), &meta); err != nil {
		return 0, nil, nil, fmt.Errorf("malformed meta in PID file %q: %w", path, err)
	}
	if meta.StartUnix <= 0 {
		return 0, nil, nil, fmt.Errorf("invalid meta in PID file %q: start_unix must be positive", path)
	}
	return pid, &spec, &meta, nil
}
