// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package closerverdict maps a `CLOSERS` row's class token to the fleet drive
// leg's verdict. It is the Go home of `scripts/closer-verdict.py`.
package closerverdict

import (
	"path/filepath"
	"sort"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/declaredwait"
)

// The class tokens `who-needs-me --section last-closers` emits.
const (
	ClassRoutine    = "routine"
	ClassAsk        = "ask"
	ClassParkedWait = "parked-wait"
	ClassNone       = "none"
)

// The verdict words the drive leg acts on.
const (
	VerdictRevive       = "revive"
	VerdictBlocked      = "blocked"
	VerdictUnverifiable = "unverifiable"
)

// The declared-wait verdicts that may widen `parked-wait`.
const (
	WaitDeclared = "declared"
	WaitExpired  = "expired"
)

// reasonExpired is the reason for the one widening: an expired declaration is not
// a wait, so the row is re-driven to re-check its observable.
const reasonExpired = "the `⏰ Ends:` declaration is expired — `declared-wait.py` has " +
	"decided it is not a wait, so the session is re-driven to re-check its observable " +
	"and work or re-park"

// verdictReason is one class's static verdict.
type verdictReason struct {
	word   string
	reason string
}

// verdicts is the class→verdict map — the whole of the class-driven half of the
// drive leg's step 4a. `ask` is `blocked` rather than a fourth verdict because the
// routine-continue table can still rescue an `approve:` on its text.
var verdicts = map[string]verdictReason{
	ClassRoutine: {VerdictRevive,
		"the turn ended on `nothing` — the session asked nothing, so a read-only nudge is allowed"},
	ClassAsk: {VerdictBlocked,
		"the turn ended on a real ask — a gate, unless step 4a's routine-continue table passes on its text"},
	ClassParkedWait: {VerdictUnverifiable,
		"`later (on …)` — clock-bound, nothing to nudge until it fires"},
	ClassNone: {VerdictUnverifiable,
		"no closer line captured — never revived on absence"},
}

// Known reports whether class is a recognised token.
func Known(class string) bool {
	_, ok := verdicts[class]
	return ok
}

// Classes returns the accepted class tokens, sorted — the message an unknown class
// prints.
func Classes() []string {
	out := make([]string, 0, len(verdicts))
	for class := range verdicts {
		out = append(out, class)
	}
	sort.Strings(out)
	return out
}

// Verdict answers `(word, reason)` for a class token.
//
// The static map is resolved FIRST, and the declaration may only widen it: only
// `parked-wait` + `expired` changes the answer, and an empty wait verdict (no
// declaration, an unreadable store, or an ambiguous prefix) is treated as LIVE —
// the safe direction.
func Verdict(class, waitVerdict string) (string, string) {
	v, ok := verdicts[class]
	if !ok {
		return "", ""
	}
	if class == ClassParkedWait && waitVerdict == WaitExpired {
		return VerdictRevive, reasonExpired
	}
	return v.word, v.reason
}

// WaitVerdictFor resolves a session's declared-wait verdict in-process, or "" on
// any failed read.
//
// session may be a full id or the digest's 8-char prefix: the digest renders the
// prefix and the store is keyed by full id, so a prefix is resolved by globbing.
// Exactly one match resolves; zero or several return "", because a guess here would
// revive a row on another session's declaration.
func WaitVerdictFor(stateDir, session string) string {
	if session == "" {
		return ""
	}
	sid := session
	if len(sid) < 36 {
		base := declaredwait.StateDir(stateDir)
		hits, err := filepath.Glob(filepath.Join(base, sid+"*.events.jsonl"))
		if err != nil || len(hits) != 1 {
			return ""
		}
		sid = strings.TrimSuffix(filepath.Base(hits[0]), ".events.jsonl")
	}
	record, ok := declaredwait.WaitRecord(declaredwait.Config{StateDir: stateDir}, sid)
	if !ok {
		return ""
	}
	return record.Verdict
}
