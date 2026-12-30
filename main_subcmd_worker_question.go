// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/workerquestion"
)

// `claude-wrapper worker-question` — the `PreToolUse` hook on `AskUserQuestion`, ported from
// `scripts/worker-question-router.py`.
//
// A tab worker's question renders a modal in its own pane, and nothing offers a manager a way to
// answer it. This hook blocks the call, posts the question as an attention card for the covering
// manager, waits for the answer, and returns it as `Manager answer, via supervisor: <label>` —
// the channel the global rules already read.
//
// ⚠️ The `.py` stays until the SC2/SC3 evidence is quoted. This subcommand is the replacement,
// not the deletion.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("worker-question", func(argv []string) int {
		return workerquestion.Main(context.Background(), workerQuestionDeps())
	})
}

// workerQuestionDeps wires the router to the live system.
func workerQuestionDeps() workerquestion.Deps {
	storeURL := os.Getenv("ATTENTION_STORE_URL")
	if storeURL == "" {
		storeURL = "http://localhost:18080"
	}
	poster := pkg.NewAttentionPoster(storeURL, nil)
	reader, _ := poster.(pkg.AttentionItemReader)
	ledger := pkg.NewLedgerClient(storeURL, nil, libtime.NewCurrentDateTime())
	stateDir := workerQuestionStateDir()

	return workerquestion.Deps{
		Env:    os.Getenv,
		Now:    time.Now,
		Stdin:  os.Stdin,
		Stderr: os.Stderr,
		LoadLedger: func() (map[string]workerquestion.LedgerRecord, bool) {
			rows, err := ledger.Rows(context.Background())
			if err != nil {
				// ⚠️ `false` is "could not read it", never "nobody is recorded": collapsing the
				// two would resolve every session as a manager and silently drop the routing.
				return nil, false
			}
			out := make(map[string]workerquestion.LedgerRecord, len(rows))
			for _, row := range rows {
				out[row.SessionID] = workerquestion.LedgerRecord{Role: row.Role, Mode: row.Mode}
			}
			return out, true
		},
		SessionID: func(payload map[string]any) string {
			// ⚠️ stdin's `session_id` first, then the env var. Never the pid: a pid names no
			// session, and a gate keyed on it would classify every call against a phantom.
			if sid, ok := payload["session_id"].(string); ok && strings.TrimSpace(sid) != "" {
				return strings.TrimSpace(sid)
			}
			return strings.TrimSpace(os.Getenv("CLAUDE_CODE_SESSION_ID"))
		},
		PostCard: func(sessionID, question string, options []string, toolUseID string, ttl time.Duration) (string, string) {
			if reader == nil {
				return "", "no attention store"
			}
			// ⚠️ No option is recommended: marking the first label would be a nudge the question
			// never carried, and the manager picks on the merits.
			built := make([]pkg.AttentionOption, 0, len(options))
			for _, label := range options {
				built = append(built, pkg.AttentionOption{Label: label})
			}
			// ⚠️ `producer_kind` is one of the store's AvailableProducerKinds (session /
			// manager / agent / cron / dark-factory) — "worker" is NOT one of them, and the
			// store answered 400 to every post with it, so the question never reached a card.
			// A worker session is a Claude Code session. `answer_mechanism: message` is what
			// makes a pick card with options legal — the store refuses options on any other
			// mechanism (`options are only allowed on a message item`).
			itemID, err := poster.Post(context.Background(), pkg.AttentionPostRequest{
				ProducerID:      sessionID,
				ProducerKind:    "session",
				LivenessRef:     "owner:" + sessionID,
				DedupKey:        workerquestion.DedupKey(sessionID, question, toolUseID, time.Now()),
				InterruptClass:  "pick",
				Payload:         question,
				AnswerMechanism: "message",
				Options:         built,
				ExpiresAt:       workerquestion.CardExpiry(ttl, time.Now()),
			})
			if err != nil {
				return "", err.Error()
			}
			return itemID, ""
		},
		Poll: func(itemID string, deadline time.Time) (string, string, string) {
			if reader == nil {
				return "", "", "poll-failed"
			}
			for {
				if !time.Now().Before(deadline) {
					return "", "", "timeout"
				}
				item, err := reader.Fetch(context.Background(), itemID)
				if err != nil {
					return "", "", "poll-failed"
				}
				// ⚠️ The repo's canonical HELD/reopened rule (answeredattribution.Classify,
				// a2a_gate_poll.cardCarriesAnswer): an open card is a HELD answer only when
				// the store recorded an answer (`answered_at`) and the delivery did not fail
				// back (`answer_delivery: failed_returned` is a reopened card — still a live
				// gate, never an answer); a closed card is an answer only when `answered_at`
				// is set (a close is a clear, not an answer). Measured 2026-12-30: card
				// 56547aee… was answered `opt-a` by the operator at 20:19:44Z while the hook
				// was polling and the hook still timed out because `state: open`
				// short-circuited the loop.
				if cardCarriesAnswer(item) {
					return pkg.DescribeAnswer(item.Answer), item.AnsweredBy, "answered"
				}
				if item.State == "open" {
					time.Sleep(2 * time.Second)
					continue
				}
				// DECLINED / HIDDEN / FAILED — none is an answer.
				return "", "", item.State
			}
		},
		WriteMarker: func(sessionID, answerer string) bool {
			return writeWorkerQuestionMarker(sessionID, answerer)
		},
		Record: func(entry map[string]any) {
			recordWorkerQuestion(stateDir, entry)
		},
	}
}

// cardCarriesAnswer mirrors the repo's canonical HELD/reopened rule
// (`answeredattribution.Classify`, `a2a_gate_poll.cardCarriesAnswer`).
//
//   - `answered` — the answer was delivered; it is an answer.
//   - `closed` — an answer only when `answered_at` is set: a close is a clear, not an answer.
//   - `open` — a HELD answer when `answered_at` is set and the delivery did not fail back
//     (`answer_delivery: failed_returned` is a reopened card — a live gate, never an answer).
//   - anything else — not an answer.
func cardCarriesAnswer(item pkg.AttentionItem) bool {
	switch item.State {
	case "answered":
		return true
	case "closed":
		return strings.TrimSpace(item.AnsweredAt) != ""
	case "open":
		if item.AnswerDelivery == "failed_returned" {
			return false
		}
		return strings.TrimSpace(item.AnsweredAt) != ""
	default:
		return false
	}
}

// workerQuestionStateDir is where the audit lines land.
func workerQuestionStateDir() string {
	if dir := strings.TrimSpace(os.Getenv("SUPERVISOR_WORKER_QUESTION_ROUTER_STATE_DIR")); dir != "" {
		return dir
	}
	return serviceStateDir("worker-question-router")
}

// recordWorkerQuestion appends one JSON line. Never raises, never changes the verdict.
func recordWorkerQuestion(dir string, entry map[string]any) {
	if dir == "" {
		return
	}
	sessionID, _ := entry["session_id"].(string)
	if !workerquestion.ValidSessionID(sessionID) {
		sessionID = "unknown-session"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	encoded, err := json.Marshal(entry)
	if err != nil {
		return
	}
	fh, err := os.OpenFile(
		filepath.Join(dir, sessionID+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644,
	)
	if err != nil {
		return
	}
	defer func() { _ = fh.Close() }()
	_, _ = fh.Write(append(encoded, '\n'))
}

// writeWorkerQuestionMarker records WHO answered, where the worker's own attention hook reads it.
//
// ⚠️ **A FRESH marker is never overwritten**, and the write MERGES into the existing dict rather
// than replacing it: the same path also holds `attention-ask`'s manager-first carrier
// (`{"answers": …}`), and a clobber would break the gate that reads those answers.
func writeWorkerQuestionMarker(sessionID, answerer string) bool {
	if !workerquestion.ValidSessionID(sessionID) {
		return false
	}
	dir := strings.TrimSpace(os.Getenv("ATTENTION_STATE_DIR"))
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		dir = filepath.Join(home, ".claude", "state", "attention")
	}
	path := filepath.Join(dir, sessionID+".answer.json")

	record := map[string]any{}
	if raw, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(raw, &record); err != nil {
			// A file this hook cannot parse may be the manager-first carrier. Do not write.
			return false
		}
	}
	if workerquestion.MarkerFresh(record, time.Now()) {
		return true
	}
	kind := workerquestion.AnswererKindOf(answerer)
	record["answerer_kind"] = kind
	record["answerer_session"] = ""
	if kind != "operator" && workerquestion.ValidSessionID(answerer) {
		record["answerer_session"] = answerer
	}
	record["ts"] = float64(time.Now().Unix())

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return false
	}
	tmp := path + "." + strconv.Itoa(os.Getpid()) + ".tmp"
	if err := os.WriteFile(tmp, encoded, 0o644); err != nil {
		return false
	}
	return os.Rename(tmp, path) == nil
}

// ensure net/http stays referenced when the poster is swapped for a test double.
var _ = http.MethodPost
