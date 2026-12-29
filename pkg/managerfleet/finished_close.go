// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/reapcloser"
)

const (
	// FinishedCloseJobName is the `job=` value of the finished-session close.
	FinishedCloseJobName = "finished-close"
	// SessionCloseCommand is what an open tab is asked to run before it is closed.
	SessionCloseCommand = "/vault-cli:session-close"

	// DefaultFinishedCloseInterval, the idle floor and the ask wait together keep a
	// finished session's close inside 30 minutes of it going idle: asked by minute
	// 20, closed on the first tick at which its close turn has settled.
	DefaultFinishedCloseInterval = 5 * time.Minute
	// finishedAskWait is how long an asked session gets to close itself. It is
	// shorter than the interval, so the tick after the ask is never a moment early.
	finishedAskWait = 4 * time.Minute
	// finishedSettle is how long an asked session must have been silent.
	finishedSettle = 2 * time.Minute
)

// The steps a finished-close line names: which act ended the session.
const (
	FinishedStepAsked  = "asked"
	FinishedStepClosed = "closed"
)

// The refusals only this job makes; every other one is a close-path token.
const (
	TokenUnfinishedPage  = "unfinished-page"
	TokenAwaitingAnswer  = "awaiting-answer"
	TokenIdleAgeUnknown  = "idle-age-unknown"
	TokenAskFailed       = "ask-failed"
	TokenTabAskedFirst   = "tab-asked-first"
	tokenUnderFloor      = "under-floor"
	tokenAskPending      = "ask-pending"
	tokenNotInRegistry   = "not-in-registry"
	tokenRegistryUnknown = "registry-unreadable"
)

// GuardedCloser is the one close path: *Stopper satisfies it.
type GuardedCloser interface {
	CloseGuarded(ctx context.Context, kind, sessionID string) (result, detail string)
}

// FinishedCloser ends an idle session whose every page is completed or aborted and
// that did not end itself: a task, goal or topic session, headless or in a tab.
//
// A tab is asked to run its own close first, so notes and progress are saved, and
// is closed by the daemon only when that did not end it. A headless session has no
// composer to type into and is closed directly, as is a tab no terminal shows.
type FinishedCloser struct {
	Rows     pkg.FinishedRowSource
	Registry pkg.SessionRegistry
	// Closer performs the close, behind its own guards.
	Closer GuardedCloser
	// Deps are the close path's readers, for the guards that run before the ask.
	Deps CloseDeps
	// Pane types the ask into a tab.
	Pane Pane
	// Slot is the drive's one-at-a-time slot, so the ask never types into a pane a
	// drive is typing into. Nil skips it.
	Slot *Driver
	// Serves reports whether this daemon owns a vault's rows. Nil serves all.
	Serves func(ctx context.Context, vault string) bool
	// Floor is how long a session must have been idle. Zero means pkg.DefaultIdleFloor.
	Floor time.Duration
	// Interval is the tick. Zero means DefaultFinishedCloseInterval.
	Interval time.Duration
	Now      libtime.CurrentDateTimeGetter
	// Logf writes one rendered line. Nil means log.Printf.
	Logf func(line string)

	// asked is touched only by Tick; the refusals are also read by the idle reaper.
	asked map[string]finishedAsk

	mutex    sync.Mutex
	refusals map[string]string
}

type finishedAsk struct {
	at  time.Time
	row pkg.FinishedRow
}

// Run ticks until ctx is done.
func (f *FinishedCloser) Run(ctx context.Context) error {
	interval := f.Interval
	if interval <= 0 {
		interval = DefaultFinishedCloseInterval
	}
	return pkg.RunTickWithGap(ctx, interval, f.now, nil, f.Tick)
}

// Tick runs one pass. An unreadable input closes nothing.
func (f *FinishedCloser) Tick(ctx context.Context) {
	rows, err := f.Rows.FinishedRows(ctx)
	if err != nil {
		f.logf(pkg.JobLine(FinishedCloseJobName, "failed", "error", strconv.Quote(err.Error())))
		return
	}
	live, err := f.live(ctx)
	if err != nil {
		f.logf(pkg.JobLine(FinishedCloseJobName, "failed", "error", strconv.Quote(err.Error())))
		return
	}
	f.settleAsks(rows, live)
	refusals := map[string]string{}
	for _, row := range rows {
		if ctx.Err() != nil {
			return
		}
		if f.Serves != nil && !f.Serves(ctx, row.Vault) {
			continue
		}
		if token := f.handle(ctx, row); token != "" {
			refusals[row.SessionID] = token
		}
	}
	f.mutex.Lock()
	f.refusals = refusals
	f.mutex.Unlock()
}

// settleAsks reports the asked sessions that ended, and forgets the ones whose
// page is no longer finished.
func (f *FinishedCloser) settleAsks(rows []pkg.FinishedRow, live map[string]pkg.RegistryEntry) {
	finished := make(map[string]bool, len(rows))
	for _, row := range rows {
		finished[row.SessionID] = true
	}
	for id, ask := range f.asked {
		if _, running := live[id]; !running {
			f.report(ask.row, FinishedStepAsked, StopClosed, "the session ended after the ask")
			delete(f.asked, id)
			continue
		}
		if !finished[id] {
			delete(f.asked, id)
		}
	}
}

// handle moves one finished session a step on. It returns the token that kept the
// session open, or "" when it was asked or closed.
func (f *FinishedCloser) handle(ctx context.Context, row pkg.FinishedRow) string {
	// Read again per session: an earlier row's ask can take seconds, and a session
	// that became busy meanwhile must not be closed.
	live, err := f.live(ctx)
	if err != nil {
		return f.refuse(row, tokenRegistryUnknown, err.Error())
	}
	entry, ok := live[row.SessionID]
	if !ok {
		return f.refuse(row, tokenNotInRegistry, "no live registry entry carries this session")
	}
	if row.OpenPage != "" {
		return f.refuse(row, TokenUnfinishedPage, "the session also holds the unfinished "+row.OpenPage)
	}
	idle, known := TranscriptAge(f.now(), row.SessionID, f.Deps.ProjectsDir)
	if !known {
		return f.refuse(row, TokenIdleAgeUnknown, "the session's transcript could not be read")
	}
	ask, asked := f.asked[row.SessionID]
	if !asked && idle < f.floor() {
		return tokenUnderFloor
	}
	if token, detail := f.guard(ctx, live, entry); token != "" {
		return f.refuse(row, token, detail)
	}
	transcript := resolveTranscriptPath(f.Deps.ProjectsDir, row.SessionID)
	verdict, _ := reapcloser.ClassifyTranscript(transcript)
	if verdict == reapcloser.Parked {
		return f.refuse(row, TokenAwaitingAnswer, "the session's last closer waits for the operator")
	}
	if asked && promptedSince(transcript, ask.at) {
		// Somebody is using the session again: the floor starts over.
		delete(f.asked, row.SessionID)
		asked = false
	}
	if asked && (f.now().Sub(ask.at) < finishedAskWait || idle < finishedSettle) {
		return tokenAskPending
	}
	if asked {
		return f.close(ctx, row, "the session did not close itself after the ask")
	}
	if idle < f.floor() {
		return tokenUnderFloor
	}
	if entry.Entrypoint == headlessEntrypoint {
		return f.close(ctx, row, "not asked: a headless session has no prompt to type into")
	}
	if verdict == reapcloser.Closed {
		return f.close(ctx, row, "not asked: the session had already run its close")
	}
	return f.ask(ctx, row, entry)
}

// guard runs the checks that hold for every session before anything is typed or
// signalled. A tab also gets the close path's whole dry run, so a session the close
// would refuse is not asked either.
func (f *FinishedCloser) guard(
	ctx context.Context, live map[string]pkg.RegistryEntry, entry pkg.RegistryEntry,
) (string, string) {
	if token, detail := KeepRefusal(ctx, f.Deps, live, entry); token != "" {
		return token, detail
	}
	if entry.Entrypoint == headlessEntrypoint {
		return "", ""
	}
	verdict := RunClose(ctx, f.Deps.withFreshAnchor(), entry.SessionID, true, false)
	if verdict.ExitCode != 0 {
		return verdict.Token, verdict.Detail
	}
	return "", ""
}

// ask types the close command into the session's tab, once.
func (f *FinishedCloser) ask(
	ctx context.Context, row pkg.FinishedRow, entry pkg.RegistryEntry,
) string {
	paneID, err := f.Pane.PaneFor(ctx, entry.PID)
	if err != nil {
		return f.refuse(row, TokenAskFailed, err.Error())
	}
	if paneID == "" {
		return f.close(ctx, row, pkg.NotAskedDetached)
	}
	if err := f.send(ctx, paneID); err != nil {
		return f.refuse(row, TokenAskFailed, err.Error())
	}
	if f.asked == nil {
		f.asked = map[string]finishedAsk{}
	}
	f.asked[row.SessionID] = finishedAsk{at: f.now(), row: row}
	f.report(row, FinishedStepAsked, "sent", SessionCloseCommand)
	return ""
}

func (f *FinishedCloser) send(ctx context.Context, paneID string) error {
	if f.Slot != nil {
		if err := f.Slot.acquire(ctx); err != nil {
			return errors.Wrap(ctx, err, "queue the ask")
		}
		defer f.Slot.release()
	}
	return f.Pane.Send(ctx, paneID, SessionCloseCommand)
}

func (f *FinishedCloser) close(ctx context.Context, row pkg.FinishedRow, why string) string {
	result, detail := f.Closer.CloseGuarded(ctx, row.Kind, row.SessionID)
	if result != StopClosed {
		return f.refuse(row, strings.TrimPrefix(result, "refused:"), detail)
	}
	delete(f.asked, row.SessionID)
	f.report(row, FinishedStepClosed, result, why)
	return ""
}

// KeepReason names why the last tick left a finished session open, or "". The idle
// reaper asks it, so this job alone decides on a finished session. It answers "" for
// a session it cannot judge or that still has work, where the idle rule applies.
func (f *FinishedCloser) KeepReason(sessionID string) string {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	switch token := f.refusals[sessionID]; token {
	case TokenUnfinishedPage, TokenIdleAgeUnknown, tokenNotInRegistry, tokenRegistryUnknown:
		return ""
	default:
		return token
	}
}

// RefuseTerminal is the guard of the terminal-task reaper, whose sessions are
// finished by definition: it names why one must stay open, or "".
func (f *FinishedCloser) RefuseTerminal(ctx context.Context, sessionID string) string {
	live, err := f.live(ctx)
	if err != nil {
		return tokenRegistryUnknown
	}
	entry, ok := live[sessionID]
	if !ok {
		return tokenNotInRegistry
	}
	if entry.Entrypoint != headlessEntrypoint {
		// That reaper cannot ask, and the daemon's own children include tabs.
		return TokenTabAskedFirst
	}
	token, _ := KeepRefusal(ctx, f.Deps, live, entry)
	return token
}

// live reads the running sessions by id, never from the registry's cached listing.
func (f *FinishedCloser) live(ctx context.Context) (map[string]pkg.RegistryEntry, error) {
	entries, err := pkg.LiveFresh(ctx, f.Registry)
	if err != nil {
		return nil, err
	}
	live := make(map[string]pkg.RegistryEntry, len(entries))
	for _, entry := range entries {
		live[entry.SessionID] = entry
	}
	return live, nil
}

// KeepRefusal applies the hold, busy and dirty-worktree guards of the close path to
// one registry entry, in that path's order. The child-table close of a headless
// session has none of the first and last, so its callers run them here.
func KeepRefusal(
	ctx context.Context, deps CloseDeps, live map[string]pkg.RegistryEntry, entry pkg.RegistryEntry,
) (string, string) {
	if reason, held := heldReason(deps.HoldStore, entry.SessionID); held {
		return TokenHeldSession, fmt.Sprintf("the session carries an operator hold (%s)", reason)
	}
	if status := strings.ToLower(strings.TrimSpace(entry.Status)); status != "idle" {
		return TokenBusyTarget, fmt.Sprintf("the session is %s, not idle", orUnknown(status))
	}
	verdict, tracked, _ := WorktreeProbe(ctx, entry.Cwd)
	if verdict != WorktreeDirty {
		return "", ""
	}
	for id, other := range live {
		if id != entry.SessionID && other.Cwd == entry.Cwd {
			return "", ""
		}
	}
	return TokenDirtyWorktree, fmt.Sprintf(
		"the session is the only one in %s, which has %d tracked change(s)", entry.Cwd, len(tracked))
}

// promptedSince reports whether anyone prompted the session after the ask, other
// than with the ask itself. An unreadable transcript reads as prompted: the floor
// starts over rather than a session being closed on no evidence.
func promptedSince(path string, at time.Time) bool {
	tail, err := reapcloser.TailLines(path, reapcloser.ScanBytes)
	if err != nil {
		return true
	}
	for _, line := range tail.Lines {
		var record struct {
			Type      string    `json:"type"`
			IsMeta    bool      `json:"isMeta"`
			Timestamp time.Time `json:"timestamp"`
			Message   struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal([]byte(line), &record) != nil || record.Timestamp.IsZero() {
			continue
		}
		if !record.Timestamp.After(at) {
			return false
		}
		if record.Type == "user" && !record.IsMeta && isPrompt(record.Message.Content) {
			return true
		}
	}
	return false
}

// isPrompt tells a typed prompt from the harness's own user records: tool results,
// command output, task notifications and the ask.
func isPrompt(content json.RawMessage) bool {
	var text string
	if json.Unmarshal(content, &text) != nil {
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(content, &blocks) != nil {
			return false
		}
		for _, block := range blocks {
			if block.Type == "text" {
				text += block.Text
			}
		}
	}
	text = strings.TrimSpace(text)
	if text == "" || text == SessionCloseCommand {
		return false
	}
	for _, prefix := range notPromptPrefixes {
		if strings.HasPrefix(text, prefix) {
			return false
		}
	}
	return true
}

// notPromptPrefixes start the user records nobody typed as a prompt: command output, a
// task notification, and the ask, which the harness records in either tag order.
var notPromptPrefixes = []string{
	"<local-command",
	"<task-notification",
	"<command-name>" + SessionCloseCommand + "<",
	"<command-message>" + strings.TrimPrefix(SessionCloseCommand, "/") + "<",
}

// refuse logs a kept session once per reason, not once per tick.
func (f *FinishedCloser) refuse(row pkg.FinishedRow, token, detail string) string {
	f.mutex.Lock()
	repeated := f.refusals[row.SessionID] == token
	f.mutex.Unlock()
	if !repeated {
		f.report(row, "-", "refused:"+token, detail)
	}
	return token
}

func (f *FinishedCloser) report(row pkg.FinishedRow, step, result, detail string) {
	f.logf(pkg.JobLine(FinishedCloseJobName, "close",
		"vault", row.Vault,
		"kind", row.Kind,
		"name", strconv.Quote(row.Name),
		"session", row.SessionID,
		"step", step,
		"result", result,
		"detail", strconv.Quote(truncateRunes(detail, maxStopLogDetail)),
	))
}

func (f *FinishedCloser) floor() time.Duration {
	if f.Floor > 0 {
		return f.Floor
	}
	return pkg.DefaultIdleFloor
}

func (f *FinishedCloser) now() time.Time {
	return f.Now.Now().Time()
}

func (f *FinishedCloser) logf(line string) {
	if f.Logf != nil {
		f.Logf(line)
		return
	}
	log.Printf("%s", line)
}
