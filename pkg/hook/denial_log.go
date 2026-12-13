// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// denialRecord is one line of the denial log.
//
// The command itself is never stored: it can carry a secret, and a denial is often
// the credential guard's own. Only the shape classes and the reason's first line are,
// which is what "this class of command is refused" is written about.
type denialRecord struct {
	TS        string   `json:"ts"`
	Epoch     float64  `json:"epoch"`
	SessionID string   `json:"session_id"`
	ToolName  string   `json:"tool_name"`
	Reason    string   `json:"reason"`
	Classes   []string `json:"cls"`
}

// AppendDenial records one denied call, and never changes its decision.
//
// Best-effort by construction: every failure path returns silently. The hook binary
// is registered as `hook || exit 2`, so a writer that surfaced an error would turn a
// full disk into a machine-wide refusal — a log must never be able to deny a call the
// guards allowed, nor to un-deny one they refused.
//
// It exists because a PreToolUse denial leaves no other trace: ToolLogGuard records
// PostToolUse, where the call has already run, so a refused call was invisible.
func AppendDenial(input Input, decision Decision) {
	if !decision.Deny {
		return
	}
	command, _ := input.BashCommand()
	now := time.Now().UTC()
	record := denialRecord{
		TS:        now.Format("2006-01-02T15:04:05.000Z"),
		Epoch:     float64(now.UnixNano()) / float64(time.Second),
		SessionID: input.SessionID,
		ToolName:  input.ToolName,
		Reason:    firstLine(decision.Reason),
		Classes:   classifyCommand(command),
	}
	data, err := json.Marshal(record)
	if err != nil {
		return
	}
	dir := denialDir()
	if err := os.MkdirAll(dir, 0o750); err != nil { //#nosec G703 -- the operator's own state dir
		return
	}
	file, err := os.OpenFile( //#nosec G304 G703 -- a dated name under the operator's own state dir
		filepath.Join(dir, now.Format("2006-01-02")+".jsonl"),
		os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600,
	)
	if err != nil {
		return
	}
	defer func() { _ = file.Close() }()
	_, _ = file.Write(append(data, '\n'))
}

// denialDir is the state directory. HOOK_DENIALS_DIR overrides it so a test never
// writes to the operator's real log.
func denialDir() string {
	if dir := os.Getenv("HOOK_DENIALS_DIR"); dir != "" {
		return dir
	}
	return filepath.Join(os.Getenv("HOME"), ".claude", "state", "hook-denials")
}

// firstLine returns the reason up to its first line break.
func firstLine(reason string) string {
	if i := strings.IndexByte(reason, '\n'); i >= 0 {
		return reason[:i]
	}
	return reason
}
