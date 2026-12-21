// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package incidentledger

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// LedgerPath is the one ledger file, from SUPERVISOR_INCIDENTS_LEDGER or the default.
func LedgerPath() string {
	if value := os.Getenv("SUPERVISOR_INCIDENTS_LEDGER"); value != "" {
		return value
	}
	dir := statehome.ServiceStateDir("incidents")
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "ledger.json")
}

// legacyLedgerPath is the pre-move ledger (`~/.claude/state/incidents/ledger.json`),
// read as a fallback when the moved ledger does not exist yet. Empty on an explicit override.
func legacyLedgerPath() string {
	if os.Getenv("SUPERVISOR_INCIDENTS_LEDGER") != "" {
		return ""
	}
	home, err := statehome.HomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".claude", "state", "incidents", "ledger.json")
}

// LockPath is the sidecar lock path.
func LockPath() string {
	return LedgerPath() + ".lock"
}

// RefusalError is a ledger this tool will not touch; the message is the refusal reason.
type RefusalError struct {
	Reason string
}

func (r *RefusalError) Error() string { return r.Reason }

// ReadLedger reads the ledger, refusing an unreadable or malformed file.
func ReadLedger() (map[string]any, *RefusalError) {
	path := LedgerPath()
	if path == "" {
		return nil, &RefusalError{Reason: "cannot resolve the incident ledger path"}
	}
	raw, err := os.ReadFile(path)
	if err != nil && errors.Is(err, os.ErrNotExist) {
		if legacy := legacyLedgerPath(); legacy != "" {
			if _, statErr := os.Stat(legacy); statErr == nil {
				path = legacy
				raw, err = os.ReadFile(path)
			}
		}
	}
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]any{"version": float64(1), "incidents": []any{}}, nil
		}
		return nil, &RefusalError{Reason: fmt.Sprintf("%s is unreadable (%s); refusing to read it as empty", path, pythonErrText(err))}
	}
	decoded, ok := decodeJSON(string(raw))
	if !ok {
		return nil, &RefusalError{Reason: fmt.Sprintf("%s is unreadable (Expecting value: line 1 column 1 (char 0)); refusing to read it as empty", path)}
	}
	data, ok := decoded.(map[string]any)
	if !ok {
		return nil, &RefusalError{Reason: fmt.Sprintf("%s is not an incident ledger (no `incidents` list)", path)}
	}
	if _, ok := data["incidents"].([]any); !ok {
		return nil, &RefusalError{Reason: fmt.Sprintf("%s is not an incident ledger (no `incidents` list)", path)}
	}
	return data, nil
}

func pythonErrText(err error) string {
	path := LedgerPath()
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch errno {
		case syscall.EISDIR:
			return fmt.Sprintf("[Errno 21] Is a directory: '%s'", path)
		case syscall.EACCES:
			return fmt.Sprintf("[Errno 13] Permission denied: '%s'", path)
		case syscall.ENOENT:
			return fmt.Sprintf("[Errno 2] No such file or directory: '%s'", path)
		}
	}
	return err.Error()
}

// WriteLedger writes the ledger via a pid-suffixed tmp and rename.
func WriteLedger(data map[string]any) error {
	path := LedgerPath()
	if path == "" {
		return errors.New("cannot resolve the incident ledger path")
	}
	if parent := filepath.Dir(path); parent != "" {
		if err := os.MkdirAll(parent, 0o750); err != nil {
			return err
		}
	}
	tmp := fmt.Sprintf("%s.tmp.%d", path, os.Getpid())
	body, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(tmp, append(body, '\n'), 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// Lock holds the sidecar lock across a read-modify-write.
type Lock struct {
	file *os.File
}

// AcquireLock opens the sidecar lock and takes an exclusive flock.
func AcquireLock(lockPath string) (*Lock, error) {
	if parent := filepath.Dir(lockPath); parent != "" {
		if err := os.MkdirAll(parent, 0o750); err != nil {
			return nil, err
		}
	}
	file, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		_ = file.Close()
		return nil, err
	}
	return &Lock{file: file}, nil
}

// Release unlocks and closes the lock.
func (l *Lock) Release() {
	if l == nil || l.file == nil {
		return
	}
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	_ = l.file.Close()
}

// FindOpen returns the one open incident for this dedup key, or nil.
func FindOpen(incidents []any, key string) map[string]any {
	for _, raw := range incidents {
		incident, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if incident["dedup_key"] == key && incident["outcome"] == PENDING {
			return incident
		}
	}
	return nil
}

// IncidentArgs are the inputs to a new incident record.
type IncidentArgs struct {
	Session         string
	Kind            string
	Owner           string
	DetectedBy      string
	CardID          string
	DeadlineSeconds *int
}

// NewIncident builds a new pending incident record.
func NewIncident(args IncidentArgs, openedAt string) map[string]any {
	key := DedupKey(args.Session, args.Kind)
	seconds := DeadlineSeconds()
	if args.DeadlineSeconds != nil {
		seconds = *args.DeadlineSeconds
	}
	opened := ParseTS(openedAt)
	deadline := ""
	if opened != nil {
		deadline = opened.Add(time.Duration(seconds) * time.Second).Format(TS_FORMAT)
	}
	detectedBy := args.DetectedBy
	if detectedBy == "" && args.Kind == "stall" {
		detectedBy = "drive:stalled@" + Now()
	}
	return map[string]any{
		"dedup_key":       key,
		"session_id":      args.Session,
		"kind":            args.Kind,
		"owner":           args.Owner,
		"opened_at":       openedAt,
		"deadline":        deadline,
		"outcome":         PENDING,
		"closed_at":       nil,
		"detected_by":     detectedBy,
		"escalated_by":    nil,
		"card_id":         args.CardID,
		"resume_evidence": nil,
	}
}

// DecodeLedgerValue decodes a JSON value the way the store does (numbers as json.Number).
func DecodeLedgerValue(text string) (any, bool) {
	return decodeJSON(text)
}
