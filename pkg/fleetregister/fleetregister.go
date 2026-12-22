// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package fleetregister writes the Fleet Manager's `worker-manager` registration.
//
// ⚠️ **The registration, not the cadence, is what `answer-path-check.py` reads.** That
// check resolves a session's `subject` and `branch` from
// `~/.claude/state/worker-manager/<session-id>.json` and refuses at that gate before it
// ever asks `manager-liveness` anything. Arming a `fleet--fleet-manager` cadence alone
// changes nothing: the probe still says `no manager registration`, and every headless
// spawn the Fleet Manager makes is still refused.
//
// ⚠️ **Why the fleet tier writes its own record rather than borrowing the
// subject-resolution block.** That block (`docs/subject-resolution.md` § Recording)
// resolves a GOAL or TOPIC page and writes its name. The Fleet Manager manages no subject
// page, so there is nothing to resolve — its subject is the fixed string `Fleet Manager`
// and its branch is `fleet`. Borrowing the block would either fail to resolve or file a
// non-subject into the goal/topic namespace.
package fleetregister

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// The fixed registration payload: the Fleet Manager has no subject page to resolve.
const (
	// Subject is the registration's subject.
	Subject = "Fleet Manager"
	// Branch is the registration's branch.
	Branch = "fleet"
)

// pythonISOTime is Python's `datetime.isoformat()` on a tz-aware UTC value, which is what
// the Python wrote: microseconds and a `+00:00` offset, not RFC3339's `Z`. The consumer
// parses this field, so the producer's own shape is kept rather than modernised.
const pythonISOTime = "2006-01-02T15:04:05.000000+00:00"

// registration is the payload, ordered as Python's `sort_keys=True` wrote it.
type registration struct {
	Branch     string `json:"branch"`
	ResolvedAt string `json:"resolved_at"`
	Subject    string `json:"subject"`
	Vault      string `json:"vault"`
}

// Dir returns the registration directory: the environment, then the default.
func Dir() string {
	for _, key := range []string{"SUPERVISOR_WORKER_MANAGER_DIR", "WORKER_MANAGER_STATE_DIR"} {
		if value := os.Getenv(key); value != "" {
			return expandHome(value)
		}
	}
	return expandHome("~/.claude/state/worker-manager")
}

// expandHome resolves a leading `~/` the way the Python's `os.path.expanduser` did.
func expandHome(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, path[2:])
}

// BareSessionID reports whether the id can be joined into a path without escaping the
// registration directory.
//
// ⚠️ A session id reaches a path join here, and this file is read as an identity
// assertion by `answer-path-check.py`, so a separator, a `..` or a NUL is refused rather
// than sanitised — a silently rewritten id would register a DIFFERENT session.
func BareSessionID(sessionID string) bool {
	if sessionID == "" || sessionID == "." || sessionID == ".." {
		return false
	}
	return !strings.ContainsAny(sessionID, "/\\\x00")
}

// Lookup returns the registered subject and branch for sessionID, ok=false when
// no readable registration exists.
//
// ⚠️ **This is the durable role lookup for the fleet tier.** A Fleet Manager's
// registration is written at spawn by `fleet-register` and outlives the session,
// so it answers "was this session the fleet-tier owner?" even after the session
// has exited and even when it has no session-ledger row — the two cases a
// transcript-title grep had to stand in for.
func Lookup(sessionID string) (subject, branch string, ok bool) {
	if !BareSessionID(sessionID) {
		return "", "", false
	}
	data, err := os.ReadFile(filepath.Join(Dir(), sessionID+".json"))
	if err != nil {
		return "", "", false
	}
	var record registration
	if err := json.Unmarshal(data, &record); err != nil {
		return "", "", false
	}
	if record.Subject == "" || record.Branch == "" {
		return "", "", false
	}
	return record.Subject, record.Branch, true
}

// Write writes the registration and returns its path.
//
// The write is atomic (temp file + rename) and the temp file is created `O_EXCL` /
// `O_NOFOLLOW` at `0o600`: this is the one file whose whole purpose is to be read by
// another process once per headless spawn, and a plain truncating write would let that
// reader see a half-written registration.
func Write(sessionID, vault string, now time.Time) (string, error) {
	if !BareSessionID(sessionID) {
		return "", errors.Errorf(context.Background(), "session id %q is not a bare filename", sessionID)
	}
	dir := Dir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", errors.Wrapf(context.Background(), err, "create %s", dir)
	}
	payload, err := json.MarshalIndent(registration{
		Branch:     Branch,
		ResolvedAt: now.UTC().Format(pythonISOTime),
		Subject:    Subject,
		Vault:      vault,
	}, "", "  ")
	if err != nil {
		return "", errors.Wrapf(context.Background(), err, "marshal registration")
	}
	payload = append(payload, '\n')

	path := filepath.Join(dir, sessionID+".json")
	temp := path + ".tmp." + strconv.Itoa(os.Getpid())
	// A stale temp from a previous round is removed first: its name is pid-derived, and a
	// pid reused after a restart would otherwise make `O_EXCL` fail forever.
	_ = os.Remove(temp)
	file, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", errors.Wrapf(context.Background(), err, "create %s", temp)
	}
	if _, err := file.Write(payload); err != nil {
		_ = file.Close()
		_ = os.Remove(temp)
		return "", errors.Wrapf(context.Background(), err, "write %s", temp)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(temp)
		return "", errors.Wrapf(context.Background(), err, "close %s", temp)
	}
	if err := os.Rename(temp, path); err != nil {
		_ = os.Remove(temp)
		return "", errors.Wrapf(context.Background(), err, "rename %s", path)
	}
	return path, nil
}
