// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

// Refusal tokens. The string IS the contract: it is the first line of stdout and
// the thing every caller branches on.
const (
	TokenUnknownSessionID = "unknown-session-id"
	TokenAmbiguousPID     = "ambiguous-pid"
	TokenHeldSession      = "held-session"
	TokenNotSelf          = "not-self"
	TokenBusyTarget       = "busy-target"
	TokenDirtyWorktree    = "dirty-worktree"
	TokenGateHeld         = "gate-held"
	TokenGateUnanswerable = "gate-unanswerable"
)

// CloseDeps is what one close invocation reads. Every directory is explicit so a
// test can point at a fabricated tree rather than the live fleet.
type CloseDeps struct {
	// RegistryDir is the session registry.
	RegistryDir string
	// HoldStore is the operator's session-holds JSON.
	HoldStore string
	// ProjectsDir holds the session transcripts.
	ProjectsDir string
	// Store reads the attention store.
	Store StoreGetter
	// SelfSessionID is the caller's own session id, from its environment.
	SelfSessionID string
	// Now is the clock, injected so a test never races the wall.
	Now time.Time
}

// CloseVerdict is one invocation's answer.
type CloseVerdict struct {
	// Token is the first stdout line when it is a refusal token. Empty when the
	// invocation reached the close outcome, whose first line is the header.
	Token string
	// Detail is the sentence after the token.
	Detail string
	// Lines is the full stdout the invocation produces, in order. For a refusal
	// it is the token then the sentence; for a close outcome it is the header,
	// then `self-close` when the caller was closing itself.
	Lines []string
	// ExitCode is 0 closed, 1 refusal/error, 2 usage.
	ExitCode int
}

// RunClose is the close path's guard sequence.
//
// ⚠️ PARTIAL: guards 1-6 of `close-worker.py`'s order — registry resolve, held,
// not-self, busy, worktree, classify. The live-workers / liveness-unknown guards,
// the task guards and the close itself are NOT here, so a session that passes
// every guard returns ExitCode 0 with no close having happened. Callers must not
// wire this in as the close yet.
//
// The ORDER is the contract: a held session refuses before busy, and busy refuses
// before the worktree, because each later guard assumes the earlier ones passed.
func RunClose(
	ctx context.Context,
	deps CloseDeps,
	sessionID string,
	dryRun, self bool,
) CloseVerdict {
	entries, err := pkg.NewSessionRegistry(deps.RegistryDir).Entries(ctx)
	if err != nil {
		return CloseVerdict{Token: TokenUnknownSessionID,
			Detail: fmt.Sprintf("the registry at %s could not be read", deps.RegistryDir), ExitCode: 1}
	}

	entry, refusal := pkg.ResolveRestartTarget(sessionID, entries)
	switch refusal {
	case pkg.RestartRefusalUnknownSessionID:
		return CloseVerdict{Token: TokenUnknownSessionID,
			Detail: fmt.Sprintf("no registry entry carries session id %s", sessionID), ExitCode: 1}
	case pkg.RestartRefusalAmbiguousPID:
		return CloseVerdict{Token: TokenAmbiguousPID,
			Detail: fmt.Sprintf("registry entries claim session %s and none owns it", sessionID), ExitCode: 1}
	}

	// Held outranks every other consideration: busy says the moment is wrong, a
	// hold says the session is not yours to touch at all.
	if reason, held := heldReason(deps.HoldStore, sessionID); held {
		return CloseVerdict{Token: TokenHeldSession,
			Detail: fmt.Sprintf("session %s carries an operator hold (%s); only the operator releases it",
				sessionID, reason), ExitCode: 1}
	}

	selfClose := false
	if self {
		if deps.SelfSessionID == "" || deps.SelfSessionID != sessionID {
			return CloseVerdict{Token: TokenNotSelf,
				Detail: fmt.Sprintf("--self target %s is not this session's own registry id (%s)",
					sessionID, orUnresolved(deps.SelfSessionID)), ExitCode: 1}
		}
		selfClose = true
	}

	if status := strings.ToLower(strings.TrimSpace(entry.Status)); status != "idle" && !selfClose {
		return CloseVerdict{Token: TokenBusyTarget,
			Detail: fmt.Sprintf("session %s is %s, not idle; a close loses the in-flight work",
				sessionID, orUnknown(status)), ExitCode: 1}
	}

	verdict, tracked, _ := WorktreeProbe(ctx, entry.Cwd)
	if verdict == WorktreeDirty && OtherOccupants(toOccupantMap(entries), entry.Cwd, sessionID) == 0 {
		return CloseVerdict{Token: TokenDirtyWorktree,
			Detail: fmt.Sprintf("session %s is the only live session in %s and that worktree has %d tracked change(s)",
				sessionID, entry.Cwd, len(tracked)), ExitCode: 1}
	}

	transcriptPath := resolveTranscriptPath(deps.ProjectsDir, sessionID)
	branch, closer := Classify(transcriptPath, entry.Entrypoint, sessionID, deps.Store)
	switch branch {
	case CloseGateHeld:
		return CloseVerdict{Token: TokenGateHeld,
			Detail: fmt.Sprintf("session %s holds an unanswered operator gate (%s)", sessionID, closer), ExitCode: 1}
	case CloseGateUnanswerable:
		return CloseVerdict{Token: TokenGateUnanswerable,
			Detail: fmt.Sprintf("session %s holds a gate no channel can release (%s)", sessionID, closer), ExitCode: 1}
	}

	// ⚠️ The live-workers guard and the task guards are NOT ported. The close
	// outcome below is the DRY-RUN shape only: nothing is signalled, and a real
	// close must not be wired to it.
	header := fmt.Sprintf("🧹 close-worker · session %s · pid %d · '%s'", sessionID, entry.PID, entry.Name)
	lines := []string{header}
	// `self-close` prints AFTER the header — measured by running both shapes; the
	// token set is what separates this outcome from a plain close, since the first
	// line is identical.
	if selfClose {
		lines = append(lines, "self-close")
	}
	return CloseVerdict{Lines: lines, ExitCode: 0}
}

// heldReason is `held_reason()`: the hold's reason, and whether one exists.
//
// A missing or corrupt store reads as "nothing held" — the safe direction here,
// because inventing a hold would refuse a close the operator asked for.
func heldReason(store, sessionID string) (string, bool) {
	if sessionID == "" || store == "" {
		return "", false
	}
	raw, err := os.ReadFile(store) //nolint:gosec // the operator's own hold store
	if err != nil {
		return "", false
	}
	var doc struct {
		Holds map[string]map[string]any `json:"holds"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return "", false
	}
	entry, ok := doc.Holds[sessionID]
	if !ok {
		return "", false
	}
	if reason, isStr := entry["reason"].(string); isStr && reason != "" {
		return reason, true
	}
	return "held", true
}

// resolveTranscriptPath finds the session's transcript, or "" when absent.
func resolveTranscriptPath(projectsDir, sessionID string) string {
	if projectsDir == "" || sessionID == "" {
		return ""
	}
	matches, err := filepath.Glob(filepath.Join(projectsDir, "*", sessionID+".jsonl"))
	if err != nil || len(matches) == 0 {
		return ""
	}
	return matches[0]
}

// toOccupantMap adapts the registry slice to OtherOccupants' map shape.
func toOccupantMap(entries []pkg.RegistryEntry) map[string]sessionidentity.Entry {
	out := make(map[string]sessionidentity.Entry, len(entries))
	for _, entry := range entries {
		out[entry.SessionID] = sessionidentity.Entry{CWD: entry.Cwd, PID: entry.PID}
	}
	return out
}

func orUnresolved(value string) string {
	if value == "" {
		return "unresolved"
	}
	return value
}

func orUnknown(value string) string {
	if value == "" {
		return "in an unknown state"
	}
	return value
}
