// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package stalledtabs

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// The withdrawal reasons recorded against a withdrawn card. Each names one of
// the three stale cases the card can fall into; the task-status case is split so
// the record says which terminal status ended it.
const (
	// WithdrawTaskCompleted — the card's task is completed.
	WithdrawTaskCompleted = "task-completed"
	// WithdrawTaskAborted — the card's task is aborted.
	WithdrawTaskAborted = "task-aborted"
	// WithdrawSessionGone — the card's session is no longer in the live registry.
	WithdrawSessionGone = "session-gone"
	// WithdrawProgressed — the worker's transcript moved after the card was posted.
	WithdrawProgressed = "progressed"
)

// WithdrawAttemptCarrier names the record the withdrawal writes on the card's
// delivery trail, carrying the reason. It is not a delivery arm: outcome `held`
// says nothing was delivered because nothing was owed — the card was withdrawn
// before an answer existed.
const WithdrawAttemptCarrier = "stalled-tabs:withdraw"

// stuckTabDedupPrefix is the dedup prefix this producer's stalled-worker cards
// carry (`stuck-tab:<slug>:<restarts>`). The escalation cards use
// `stuck-tab-capped:` and are deliberately outside it.
const stuckTabDedupPrefix = "stuck-tab:"

// stalledCardPayloadPattern reads the task name and the truncated session id out
// of the card payload postCard composes:
//
//	STALLED TAB WORKER: <task> (<sid8>) has made no progress for 2+ sweeps. …
var stalledCardPayloadPattern = regexp.MustCompile(
	`^STALLED TAB WORKER: (.*) \(([0-9a-fA-F]{8})\) has made no progress`,
)

// OpenCard is the slice of an open attention item the withdrawal pass reads.
type OpenCard struct {
	ItemID     string
	ProducerID string
	DedupKey   string
	Payload    string
	State      string
	AnsweredAt string
	CreatedAt  string
}

// WithdrawDeps is everything the withdrawal pass reads and writes. A nil
// TranscriptMtime or Logf resolves to its production default.
type WithdrawDeps struct {
	// OpenCards lists the attention store's open cards.
	OpenCards func(ctx context.Context) ([]OpenCard, error)
	// Close withdraws one card from the store.
	Close func(ctx context.Context, itemID string) error
	// RecordReason records the withdrawal reason against the card. Nil skips the
	// record and closes anyway.
	RecordReason func(ctx context.Context, itemID, reason string) error
	// TaskStatus reads the task page's status by title. An error is a failed
	// read, never "not found": the card stays open.
	TaskStatus func(ctx context.Context, task string) (string, error)
	// SessionLive reports whether a live session's id starts with sessionPrefix.
	// An error is a failed read, never "gone": the card stays open.
	SessionLive func(ctx context.Context, sessionPrefix string) (bool, error)
	// TranscriptMtime returns the newest transcript mtime for a session whose id
	// starts with sessionPrefix, or nil when no transcript exists. Nil resolves to
	// DefaultTranscriptMtime.
	TranscriptMtime func(ctx context.Context, sessionPrefix string) (*time.Time, error)
	// Logf writes the pass's own lines. Nil means log.Printf.
	Logf func(line string)
}

// resolved fills the zero-valued seams with their production defaults.
func (d WithdrawDeps) resolved() WithdrawDeps {
	if d.TranscriptMtime == nil {
		d.TranscriptMtime = DefaultTranscriptMtime
	}
	if d.Logf == nil {
		d.Logf = func(line string) { log.Printf("%s", line) }
	}
	return d
}

// Withdraw closes every open stalled-worker card this producer posted whose
// stall is over: the task is completed or aborted, the session is gone from the
// live registry, or the worker's transcript moved after the card was posted.
//
// A card the operator already answered is never withdrawn — the leg's poll path
// still acts on that answer. Any unreadable probe (task status, liveness,
// transcript mtime, card payload or created_at) fails closed: the card is left
// open and the read error is recorded on the pass's log line.
//
// A listing failure is returned after being logged; per-card failures are logged
// and never stop the remaining cards.
func Withdraw(ctx context.Context, deps WithdrawDeps) error {
	deps = deps.resolved()
	if deps.OpenCards == nil {
		return errors.New(ctx, "stalled-tabs withdraw has no open-card source")
	}
	cards, err := deps.OpenCards(ctx)
	if err != nil {
		deps.Logf(fmt.Sprintf(
			"action=stalled-tabs-withdraw result=error reason=%q",
			err.Error(),
		))
		return errors.Wrap(ctx, err, "list open cards failed")
	}
	for _, card := range cards {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !strings.HasPrefix(card.DedupKey, stuckTabDedupPrefix) {
			continue
		}
		withdrawOne(ctx, deps, card)
	}
	return nil
}

// withdrawOne decides and withdraws one open stalled-worker card.
func withdrawOne(ctx context.Context, deps WithdrawDeps, card OpenCard) {
	// ⚠️ An answered card is the operator's answer still owed to the leg's poll
	// path. The withdrawal must never drop it, and a card not in the open state is
	// already gone from the board.
	if card.AnsweredAt != "" || (card.State != "" && card.State != "open") {
		return
	}
	subject, ok := parseStalledCardSubject(card.Payload)
	if !ok {
		logWithdrawReadError(ctx, deps, card, "payload",
			errors.New(ctx, "card payload names no task and session"))
		return
	}
	postedAt, err := time.Parse(time.RFC3339, strings.TrimSpace(card.CreatedAt))
	if err != nil {
		logWithdrawReadError(ctx, deps, card, "created_at",
			errors.Wrap(ctx, err, "card carries no parseable created_at"))
		return
	}
	reason, err := withdrawalReason(ctx, deps, subject, postedAt)
	if err != nil {
		logWithdrawReadError(ctx, deps, card, "read", err)
		return
	}
	if reason == "" {
		// Genuinely stalled live worker: its card stays open for the operator.
		return
	}
	if deps.RecordReason != nil {
		if err := deps.RecordReason(ctx, card.ItemID, reason); err != nil {
			deps.Logf(fmt.Sprintf(
				"action=stalled-tabs-withdraw result=record-failed item=%s reason=%s task=%q session=%s error=%q",
				card.ItemID, reason, subject.Task, subject.SessionPrefix, err.Error(),
			))
			return
		}
	}
	if deps.Close == nil {
		deps.Logf(fmt.Sprintf(
			"action=stalled-tabs-withdraw result=close-unwired item=%s reason=%s task=%q session=%s",
			card.ItemID, reason, subject.Task, subject.SessionPrefix,
		))
		return
	}
	if err := deps.Close(ctx, card.ItemID); err != nil {
		deps.Logf(fmt.Sprintf(
			"action=stalled-tabs-withdraw result=close-failed item=%s reason=%s task=%q session=%s error=%q",
			card.ItemID, reason, subject.Task, subject.SessionPrefix, err.Error(),
		))
		return
	}
	deps.Logf(fmt.Sprintf(
		"action=stalled-tabs-withdraw result=withdrawn item=%s reason=%s task=%q session=%s",
		card.ItemID, reason, subject.Task, subject.SessionPrefix,
	))
}

// withdrawalReason returns the reason to withdraw the card, or "" to keep it.
// Any probe error is returned so the caller fails closed and leaves the card
// open with the read error recorded.
func withdrawalReason(
	ctx context.Context,
	deps WithdrawDeps,
	subject stalledCardSubject,
	postedAt time.Time,
) (string, error) {
	if deps.TaskStatus == nil || deps.SessionLive == nil || deps.TranscriptMtime == nil {
		return "", errors.New(ctx, "withdrawal probes are not wired")
	}
	status, err := deps.TaskStatus(ctx, subject.Task)
	if err != nil {
		return "", errors.Wrap(ctx, err, "read task status failed")
	}
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed":
		return WithdrawTaskCompleted, nil
	case "aborted":
		return WithdrawTaskAborted, nil
	}
	live, err := deps.SessionLive(ctx, subject.SessionPrefix)
	if err != nil {
		return "", errors.Wrap(ctx, err, "read session liveness failed")
	}
	if !live {
		return WithdrawSessionGone, nil
	}
	mtime, err := deps.TranscriptMtime(ctx, subject.SessionPrefix)
	if err != nil {
		return "", errors.Wrap(ctx, err, "read transcript mtime failed")
	}
	if mtime != nil && mtime.After(postedAt) {
		return WithdrawProgressed, nil
	}
	return "", nil
}

// stalledCardSubject is the task and session prefix a card's payload names.
type stalledCardSubject struct {
	Task          string
	SessionPrefix string
}

// parseStalledCardSubject reads the task name and 8-char session id out of the
// card payload. A payload this leg did not compose parses as false, and the card
// is left open rather than guessed at.
func parseStalledCardSubject(payload string) (stalledCardSubject, bool) {
	matches := stalledCardPayloadPattern.FindStringSubmatch(strings.TrimSpace(payload))
	if len(matches) != 3 {
		return stalledCardSubject{}, false
	}
	task := strings.TrimSpace(matches[1])
	if task == "" {
		return stalledCardSubject{}, false
	}
	return stalledCardSubject{
		Task:          task,
		SessionPrefix: strings.ToLower(matches[2]),
	}, true
}

// logWithdrawReadError records an unreadable probe and leaves the card open.
func logWithdrawReadError(ctx context.Context, deps WithdrawDeps, card OpenCard, probe string, err error) {
	deps.Logf(fmt.Sprintf(
		"action=stalled-tabs-withdraw result=read-error item=%s probe=%s error=%q",
		card.ItemID, probe, err.Error(),
	))
}

// DefaultTranscriptMtime finds the newest transcript whose file name starts with
// sessionPrefix and ends in `.jsonl` under the Claude projects directory, or nil
// when none exists. A directory read failure is an error (fail closed).
//
// ⚠️ A prefix — not a full id — is accepted because the card payload carries only
// the 8-char session id `postCard` truncates to; the leg's own pre-post check
// passes the full id and matches the same file.
func DefaultTranscriptMtime(ctx context.Context, sessionPrefix string) (*time.Time, error) {
	prefix := strings.TrimSpace(sessionPrefix)
	if prefix == "" {
		return nil, nil
	}
	projectsDir := projectsDirPath()
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, errors.Wrapf(ctx, err, "read projects dir %s failed", projectsDir)
	}
	var newest *time.Time
	for _, entry := range entries {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !entry.IsDir() {
			continue
		}
		files, readErr := os.ReadDir(filepath.Join(projectsDir, entry.Name()))
		if readErr != nil {
			return nil, errors.Wrapf(ctx, readErr, "read project dir %s failed", entry.Name())
		}
		for _, file := range files {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			name := file.Name()
			if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".jsonl") {
				continue
			}
			info, infoErr := file.Info()
			if infoErr != nil {
				return nil, errors.Wrapf(ctx, infoErr, "stat transcript %s failed", name)
			}
			modified := info.ModTime()
			if newest == nil || modified.After(*newest) {
				mod := modified
				newest = &mod
			}
		}
	}
	return newest, nil
}

// projectsDirPath is the Claude projects directory: `$CLAUDE_CONFIG_DIR/projects`
// or `~/.claude/projects`, matching the Python `_projects_dir` the transcript
// readers use.
func projectsDirPath() string {
	config := os.Getenv("CLAUDE_CONFIG_DIR")
	if config == "" {
		home, err := statehome.HomeDir()
		if err != nil || home == "" {
			home = "."
		}
		config = filepath.Join(home, ".claude")
	}
	return filepath.Join(config, "projects")
}
