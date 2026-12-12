// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionanswer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// The attribution half of `attention-answer.py`: who answered a card, and the marker that
// records it for the answering session's own hook to stamp on its close line.

// AnswererKinds are the kinds the hook accepts. Anything else is ignored there, so an
// unknown value would be a write that can never be read.
var AnswererKinds = []string{"manager", "operator", "other"}

// operatorArmExact, operatorArmSubstr and operatorArmPrefix name the arms that speak for the
// operator, mirroring `attention-placement.py`'s `answer_tier`. An operator-tier card may be
// answered only by one of these; every other arm is a lower tier.
var (
	operatorArmExact  = []string{"operator"}
	operatorArmSubstr = []string{"attention-board"}
	operatorArmPrefix = []string{"supervisor:attention-next"}
)

// answerMarkerUUID is a Claude session id — the only thing the hook keys a marker on.
// Validated before the value reaches a filesystem path.
var answerMarkerUUID = regexp.MustCompile(
	`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`,
)

// ResolvedSessionID is the session id of whoever is running this arm, or "".
//
// Claude Code exports CLAUDE_CODE_SESSION_ID into any Bash a session runs, so the arm's own
// session is resolvable without the caller passing a flag. A spawned child is deliberately
// stripped of it, so "" is a real case rather than a bug, and it is reported rather than
// papered over: the store counts a *set* `resolved_by` as a manager resolution, so a blank
// string would read as one and reintroduce the false positive the field exists to close.
func ResolvedSessionID() string {
	return os.Getenv("CLAUDE_CODE_SESSION_ID")
}

// IsOperatorArm reports whether answeredBy names the operator's own answer surface.
func IsOperatorArm(answeredBy string) bool {
	for _, exact := range operatorArmExact {
		if answeredBy == exact {
			return true
		}
	}
	for _, substr := range operatorArmSubstr {
		if strings.Contains(answeredBy, substr) {
			return true
		}
	}
	for _, prefix := range operatorArmPrefix {
		if strings.HasPrefix(answeredBy, prefix) {
			return true
		}
	}
	return false
}

// AnswererForArm returns the marker pair for the arm that answered, derived from the arm.
//
// Derived, never defaulted: a hardcoded `operator` wrote the operator's marker for a
// manager's answer, which counts a manager's answer as operator load and makes any "zero
// answered by a manager" criterion unable to fail.
func AnswererForArm(answeredBy, resolvedBy string) (string, string) {
	if IsOperatorArm(answeredBy) {
		// The board and the operator are arms, not sessions: naming the relaying session as
		// the answerer would be the same misattribution one field over.
		return "", "operator"
	}
	return resolvedBy, "manager"
}

// WriteAnswerMarker records who answered producerID's item, for its own hook to stamp on
// close. Best-effort and never returns an error: this is a measurement side-channel, and
// failing to record WHO answered must never stop the answer being delivered.
//
// It reports whether the marker landed. A false return is not an error — the answer stands.
func WriteAnswerMarker(stateDir, producerID, answererSession, answererKind string) bool {
	if !containsString(AnswererKinds, answererKind) {
		return false
	}
	// ⚠️ Validated as a UUID, not merely non-empty. `producerID` is external store data —
	// the store is an unauthenticated localhost endpoint — and it is interpolated into a
	// filesystem path. An absolute value makes `filepath.Join` discard the state dir, and
	// `..` segments walk out of it; both would write a marker the hook never reads, or over
	// a file that has nothing to do with attention.
	if !answerMarkerUUID.MatchString(producerID) {
		return false
	}
	path := filepath.Join(stateDir, producerID+".answer.json")
	// pid-suffixed temp + rename: a fixed `.tmp` lets two concurrent writers interleave, and
	// a crash between write and rename orphans it.
	tmp := path + "." + itoa(os.Getpid()) + ".tmp"
	body, err := json.Marshal(struct {
		AnswererSession string  `json:"answerer_session"`
		AnswererKind    string  `json:"answerer_kind"`
		TS              float64 `json:"ts"`
	}{
		AnswererSession: answererSession,
		AnswererKind:    answererKind,
		// EPOCH SECONDS, not milliseconds: the hook parses with `float()` and compares
		// against `time.time()`. Milliseconds read as ~50 000 years ahead, which the hook
		// rejects as future-dated — silently.
		TS: float64(time.Now().UnixNano()) / 1e9,
	})
	if err != nil {
		return false
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return false
	}
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		_ = os.Remove(tmp)
		return false
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return false
	}
	return true
}

// containsString reports whether values holds want.
func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// itoa renders an int without importing strconv for one call site.
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := make([]byte, 0, 12)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}
