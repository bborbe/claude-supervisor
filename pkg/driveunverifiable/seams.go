// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package driveunverifiable

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/paneclient"
)

// Runner runs one external command and returns its streams and exit code.
//
// It is injected rather than called directly so every seam is testable without a WezTerm, a
// python3 or a session registry.
type Runner func(name string, args []string) (stdout, stderr string, code int, err error)

// ReadLedger is the round ledger, or a reason it could not be read.
//
// ⚠️ **A refusal is never an empty ledger.** `(nil, reason)` and `({}, nil)` are different
// answers: the first says the read failed, the second says the read succeeded and the ledger is
// empty. Collapsing them makes a broken read look like a quiet round.
//
// `claude-wrapper drive-ledger read` normalises every entry through `canonical()`, so a
// value read back is already a clean non-negative int and this file needs no second
// coercion rule.
//
// ⚠️ **The default is the Go command, never `python3 scripts/drive-ledger.py`** — the
// Python was deleted when the port merged (2026-12-14). `script` is the test seam only:
// when it is empty the read goes through `claude-wrapper drive-ledger read`.
func ReadLedger(run Runner, script string) (map[string]any, string) {
	name, args := "claude-wrapper", []string{"drive-ledger", "read"}
	if script != "" {
		name, args = script, []string{"read"}
	}
	stdout, stderr, code, err := run(name, args)
	if err != nil || code != 0 {
		reason := strings.TrimSpace(stderr)
		if reason == "" {
			reason = "drive-ledger read refused"
		}
		return nil, reason
	}
	var ledger map[string]any
	if err := json.Unmarshal([]byte(stdout), &ledger); err != nil {
		return nil, "drive-ledger read emitted unparseable JSON: " + err.Error()
	}
	return ledger, ""
}

// PaneText is the pane's visible screen read through the claude-wrapper pane text
// route, or nil when it cannot be read.
//
// ⚠️ **nil is not an empty screen.** An unreadable pane and a pane rendering no closer are
// different states — the first says the read failed, the second says the session showed nothing —
// and folding them together lets a broken read render as a session with nothing to say.
//
// The Runner argument is retained for the callers' signature and is unused: the read
// goes through the wrapper route, not a subprocess.
func PaneText(_ Runner, pane string) *string {
	id, err := strconv.Atoi(pane)
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := paneclient.FromEnv().ReadText(ctx, id, false)
	if err != nil {
		return nil
	}
	return &out
}

// RenderLink is gone: the jump target is rendered in-process by `pkg/jumplink`
// (the port of `scripts/jump-link.py`), wired at the command layer.
