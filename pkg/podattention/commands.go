// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package podattention

import "io"

// SessionIDEnv is the variable Claude Code exports into any Bash a session runs.
const SessionIDEnv = "CLAUDE_CODE_SESSION_ID"

// ResolvedSessionID is the session id of whoever is running this arm, or "".
//
// ⚠️ **A spawned child is deliberately stripped of the variable, so "" is a real case
// rather than a bug** — and it is refused by the caller rather than papered over, because
// an item with no producer can never be polled back by anyone.
func ResolvedSessionID(environ map[string]string) string {
	return environ[SessionIDEnv]
}

// ProducerOrRefuse returns the producer id, or "" once the refusal is printed.
func ProducerOrRefuse(explicit string, environ map[string]string, out io.Writer) string {
	producerID := explicit
	if producerID == "" {
		producerID = ResolvedSessionID(environ)
	}
	if producerID == "" {
		_, _ = io.WriteString(out, "REFUSED: no --producer-id and "+SessionIDEnv+" is unset, "+
			"so this item would have no producer to poll it back. Pass --producer-id explicitly.\n")
		return ""
	}
	return producerID
}

// Guard prints the auth refusal if the store is remote and unauthenticated, and reports
// whether the caller must refuse.
func Guard(deps StoreDeps, out io.Writer) bool {
	reason := AuthRefusal(deps.Store, deps.Token)
	if reason == nil {
		return false
	}
	_, _ = io.WriteString(out, *reason+"\n")
	return true
}
