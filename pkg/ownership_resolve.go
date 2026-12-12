// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

// This file ports the resolution layer of `scripts/owner.py`: `registration`,
// `of_session` and `of_page`. The pure verdict table (`VerdictOf`) already lives
// in `pkg/ownership_verdict.go`; the probes already exist as
// `NewSessionLivenessProbe` and `NewLoopStateProbe`. What was missing is the
// join: read a session's own registration, then combine its liveness with its
// subject's loop into one `Ownership`.
//
// ⚠️ **`cannot-tell` never collapses into `not-owner`.** `not-owner` is what
// licenses a caller to hand the subject to another keeper, so answering it on a
// failed read licenses a SECOND writer on a subject whose first is merely
// unmeasurable. Every branch below preserves that direction.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/ownership"
)

// Ownership is the Go mirror of owner.py's frozen `Ownership` dataclass: one
// answer, why, and the two facts it was built from.
type Ownership struct {
	Verdict   string
	Reason    string
	Session   string
	Loop      string
	SessionID string
	Detail    string
}

// IsOwner reports whether this answer is a definite owner.
func (o Ownership) IsOwner() bool { return o.Verdict == OwnershipOwner }

// IsCannotTell reports whether the probe could not decide (or the loop says the
// manager is deliberately not running). It is never a synonym for not-owner.
func (o Ownership) IsCannotTell() bool { return o.Verdict == OwnershipCannotTell }

// Describe renders "session <word>, loop <word>", the two facts in one phrase.
func (o Ownership) Describe() string {
	return fmt.Sprintf("session %s, loop %s", o.Session, o.Loop)
}

// OwnershipProbes is the injectable surface the resolutions read. A nil field is
// filled from DefaultOwnershipProbes.
type OwnershipProbes struct {
	// SessionVerdict answers a session's liveness word. nil uses the default probe.
	SessionVerdict func(ctx context.Context, sessionID string) (string, error)
	// LoopState answers a subject's loop state and detail. nil uses the default probe.
	LoopState func(ctx context.Context, subject, branch, vault string) (state, detail string, err error)
	// Registration resolves a session id to its subject and branch. nil uses
	// ManagerRegistration.
	Registration func(sessionID string) (subject, branch, reason string)
}

// DefaultOwnershipProbes wires the probes the daemon already runs.
func DefaultOwnershipProbes() OwnershipProbes {
	return OwnershipProbes{
		SessionVerdict: NewSessionLivenessProbe(SessionLivenessScript),
		LoopState:      NewLoopStateProbe(NewInProcessManagerLiveness()),
		Registration:   ManagerRegistration,
	}
}

// ManagerRegistrationDir resolves the per-session subject registrations.
//
// `SUPERVISOR_WORKER_MANAGER_DIR` wins over `WORKER_MANAGER_STATE_DIR`, matching
// owner.py's own precedence; the default is `~/.claude/state/worker-manager`.
func ManagerRegistrationDir() string {
	if v := os.Getenv("SUPERVISOR_WORKER_MANAGER_DIR"); v != "" {
		return ownershipExpandHome(v)
	}
	if v := os.Getenv(ManagerStateDirEnv); v != "" {
		return ownershipExpandHome(v)
	}
	return ownershipExpandHome(DefaultManagerStateDir)
}

// ownershipExpandHome expands a leading `~`, falling back to the raw value when
// the home directory cannot be resolved.
func ownershipExpandHome(path string) string {
	expanded, err := expandHome(path)
	if err != nil {
		return path
	}
	return expanded
}

// ManagerRegistration returns (subject, branch, reason) for a manager session —
// ("", "", reason) on a failed read. The record is written by the tier
// resolution at arm time, so it carries the subject the manager itself resolved,
// not a guess from a session name.
//
// ⚠️ The id is joined into a path, so it must be a bare filename: a value
// carrying `/`, `\` or `..` would read an arbitrary `*.json` outside the
// registration dir.
func ManagerRegistration(sessionID string) (subject, branch, reason string) {
	return ManagerRegistrationIn(ManagerRegistrationDir(), sessionID)
}

// ManagerRegistrationIn is ManagerRegistration against an explicit directory,
// the seam a test uses to point at a temp dir.
func ManagerRegistrationIn(dir, sessionID string) (subject, branch, reason string) {
	if sessionID == "" {
		return "", "", "no session id to resolve"
	}
	if sessionID == "." || sessionID == ".." || strings.ContainsAny(sessionID, "/\\\x00") {
		return "", "", fmt.Sprintf(
			"session id %s is not a bare filename", pyRepr(sessionID))
	}
	path := filepath.Join(dir, sessionID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", fmt.Sprintf("no manager registration at %s", path)
		}
		return "", "", fmt.Sprintf("%s is unreadable (%v)", path, err)
	}
	var value any
	if decodeErr := json.Unmarshal(data, &value); decodeErr != nil {
		return "", "", fmt.Sprintf("%s is unreadable (%v)", path, decodeErr)
	}
	record, ok := value.(map[string]any)
	if !ok {
		return "", "", fmt.Sprintf("%s is not a registration object", path)
	}
	sub, subOK := record["subject"].(string)
	br, brOK := record["branch"].(string)
	// isinstance(subject, str) is load-bearing: a list or number is truthy in
	// Python, so a bare `not subject` check would let it reach os.path.join as a
	// non-string and raise a TypeError out of the resolver — neither a verdict nor
	// cannot-tell.
	if !subOK || sub == "" || !brOK || !ownershipBranchKnown(br) {
		return "", "", fmt.Sprintf("%s carries no usable subject/branch", path)
	}
	return sub, br, ""
}

// ownershipBranchKnown reports whether branch is one manager-liveness knows.
func ownershipBranchKnown(branch string) bool {
	switch branch {
	case "goal", "topic", "fleet", "task":
		return true
	}
	return false
}

// OfSession resolves a session id, reading its loop from its own registration
// when no subject is given.
func OfSession(
	ctx context.Context,
	probes OwnershipProbes,
	sessionID string,
	subject string,
	branch string,
) Ownership {
	probes = probes.withDefaults()
	if sessionID == "" {
		loop, detail := LoopStateNone, ""
		if subject != "" {
			loop, detail = runLoopState(ctx, probes, subject, branch, "")
		}
		verdict, reason := VerdictOf(SessionVerdictNone, loop)
		return Ownership{verdict, reason, SessionVerdictNone, loop, "", detail}
	}
	if subject == "" {
		resolved, resolvedBranch, why := probes.Registration(sessionID)
		if resolved == "" {
			session := runSessionVerdict(ctx, probes, sessionID)
			verdict, reason := VerdictOf(session, SessionVerdictNone)
			// A live session with no registration is not an owner on evidence we
			// do not have. The registration's own reason rides in detail so a
			// reader can act on it.
			return Ownership{verdict, reason, session, SessionVerdictNone, sessionID, why}
		}
		subject = resolved
		branch = resolvedBranch
	}
	session := runSessionVerdict(ctx, probes, sessionID)
	loop, detail := runLoopState(ctx, probes, subject, branch, "")
	verdict, reason := VerdictOf(session, loop)
	return Ownership{verdict, reason, session, loop, sessionID, detail}
}

// OfPage resolves the manager a goal or topic page records, reading that
// subject's loop.
func OfPage(
	ctx context.Context,
	probes OwnershipProbes,
	fm string,
	subject string,
	branch string,
	vault string,
) Ownership {
	probes = probes.withDefaults()
	sessionID := ownership.PageSessionID(fm)
	loop, detail := runLoopState(ctx, probes, subject, branch, vault)
	session := SessionVerdictNone
	if sessionID != "" {
		session = runSessionVerdict(ctx, probes, sessionID)
	}
	verdict, reason := VerdictOf(session, loop)
	return Ownership{verdict, reason, session, loop, sessionID, detail}
}

// withDefaults fills every nil probe from DefaultOwnershipProbes.
func (p OwnershipProbes) withDefaults() OwnershipProbes {
	defaults := DefaultOwnershipProbes()
	if p.SessionVerdict == nil {
		p.SessionVerdict = defaults.SessionVerdict
	}
	if p.LoopState == nil {
		p.LoopState = defaults.LoopState
	}
	if p.Registration == nil {
		p.Registration = defaults.Registration
	}
	return p
}

// runSessionVerdict reads one session's liveness, folding a probe error into
// UNKNOWN — never death.
func runSessionVerdict(
	ctx context.Context,
	probes OwnershipProbes,
	sessionID string,
) string {
	verdict, err := probes.SessionVerdict(ctx, sessionID)
	if err != nil {
		return SessionVerdictUnknown
	}
	return verdict
}

// runLoopState reads one subject's loop, folding a probe error into UNREADABLE —
// never INVALID.
func runLoopState(
	ctx context.Context,
	probes OwnershipProbes,
	subject string,
	branch string,
	vault string,
) (string, string) {
	state, detail, err := probes.LoopState(ctx, subject, branch, vault)
	if err != nil {
		return LoopStateUnreadable, ""
	}
	return state, detail
}
