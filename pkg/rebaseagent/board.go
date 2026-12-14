// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package rebaseagent

import (
	"net/url"
	"strconv"
	"strings"
	"time"
)

// The board's own identity and routing constants.
const (
	BoardStoreEnv        = "ATTENTION_STORE_URL"
	BoardTokenEnv        = "ATTENTION_STORE_TOKEN"
	BoardProducerID      = "rebase-agent"
	BoardProducerKind    = "cron"
	BoardLivenessRef     = "owner:operator"
	BoardAnswerMechanism = "ack"
	BoardInterruptClass  = "approve"
)

// BoardLocalHosts are the hosts that count as loopback.
var BoardLocalHosts = []string{"localhost", "127.0.0.1", "::1"}

// BoardStore is the store base URL, or "" when no board is configured.
func BoardStore(env Env) string {
	return strings.TrimRight(strings.TrimSpace(env(BoardStoreEnv)), "/")
}

// BoardToken is the store token, or "".
func BoardToken(env Env) string { return strings.TrimSpace(env(BoardTokenEnv)) }

// BoardHost is the store's hostname, or "".
func BoardHost(store string) string {
	parsed, err := url.Parse(store)
	if err != nil {
		return ""
	}
	return strings.Trim(parsed.Hostname(), "[]")
}

// BoardRefusal is why this store must not be posted to, or "" when it may.
//
// ⚠️ **The guard exists so that *absent* and *safe* coincide.** An unauthenticated
// non-loopback store lets anything that can reach the port read every card and release every
// gate, which is strictly worse than the gap this closes. Loopback with no token is the
// legitimate local case.
func BoardRefusal(env Env) string {
	store := BoardStore(env)
	if store == "" {
		return BoardStoreEnv + " is unset — no board write"
	}
	if BoardToken(env) != "" {
		return ""
	}
	host := BoardHost(store)
	for _, local := range BoardLocalHosts {
		if host == local {
			return ""
		}
	}
	return "REFUSED: " + store + " is not loopback and " + BoardTokenEnv +
		" is unset — an unauthenticated remote store is readable by anything that can reach it"
}

// BoardPayload is the card's own text: what is behind, and the exact line to run.
//
// ⚠️ **The line is carried verbatim** because it is the operator's next action. The SHA inside
// it is the lease pin within a command, not prose — removing it would make the command unsafe to
// paste.
func BoardPayload(row Row) string {
	return row.Repo + "#" + sprint(row.PR) + " (" + row.Branch + ") is behind master and " +
		"rebases cleanly. Run this line to update the branch:\n\n" + row.PushLine
}

// BoardContext is the fixed explanation attached to every card.
func BoardContext() string {
	return "The agent rebases every behind-master open PR in a scratch worktree, verifies " +
		"the result, and never pushes. The line is this run's own output, reproduced " +
		"verbatim; it names the clone path the run used, so compare it with your own " +
		"checkout before running it."
}

// BoardBody is the push body for one row. Pure — the caller supplies the deadline.
//
// ⚠️ **The dedup key is per PR**, so a sweep that keeps finding the same branch refreshes ONE
// card rather than stacking a new one each round.
func BoardBody(row Row, expiresAt string) map[string]any {
	return map[string]any{
		"producer_id":      BoardProducerID,
		"producer_kind":    BoardProducerKind,
		"provenance_class": "explicit",
		"liveness_ref":     BoardLivenessRef,
		"dedup_key":        BoardProducerID + ":" + row.Repo + "#" + sprint(row.PR),
		"answer_mechanism": BoardAnswerMechanism,
		"interrupt_class":  BoardInterruptClass,
		"payload":          BoardPayload(row),
		"context":          BoardContext(),
		"expires_at":       expiresAt,
	}
}

// sprint renders a row value the way the Python's f-string did.
func sprint(value any) string {
	switch v := value.(type) {
	case nil:
		return "-"
	case string:
		return v
	case int:
		return strconv.Itoa(v)
	default:
		return ""
	}
}

// BoardCardTTL is how long a push-line card lives.
const BoardCardTTL = 3600 * time.Second

// BoardPoster posts one card body and returns its item id.
type BoardPoster func(store, token string, body map[string]any) (string, error)

// PostPushLine posts one row's push line and returns `(itemID, errorReason)`.
//
// ⚠️ **Never returns an error as a failure of the sweep.** A board that is down must not turn a
// rebase verdict into an ERROR, and the run record still carries the line — the reason is
// returned so the record can name it and the operator can tell "no card" from "no push line".
func PostPushLine(
	env Env,
	row Row,
	now time.Time,
	post BoardPoster,
) (itemID, reason string) {
	if refusal := BoardRefusal(env); refusal != "" {
		return "", refusal
	}
	deadline := now.UTC().Add(BoardCardTTL).Format("2006-01-02T15:04:05-07:00")
	item, err := post(BoardStore(env), BoardToken(env), BoardBody(row, deadline))
	if err != nil {
		return "", err.Error()
	}
	return item, ""
}

// BoardPostRow posts one row's push line and records the outcome on the row.
//
// ⚠️ **It owns its own catch so that nothing the board can do reaches the verdict.** The
// alternative costs a sweep its whole record over one truncated HTTP response — and a row that
// carries `board_item_id` unset is how a reader tells "no transfer" from "a build that never
// learned the field".
func BoardPostRow(
	env Env,
	row Row,
	now time.Time,
	post BoardPoster,
	warn func(string),
) Row {
	itemID, boardError := PostPushLine(env, row, now, post)
	row.BoardItem = itemID
	if boardError != "" {
		row.BoardError = boardError
		if warn != nil {
			warn("board: " + boardError)
		}
	}
	return row
}
