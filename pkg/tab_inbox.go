// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bborbe/errors"
	"github.com/bborbe/run"
	libtime "github.com/bborbe/time"
	"github.com/golang/glog"
)

// TabInbox is the inbox of interactive tab sessions. It types a message into the
// session's own input box. The contract is docs/inbox.md § Tab sessions.
type TabInbox interface {
	// Enqueue records one item for a live tab session and starts its delivery.
	// The item is on disk when it returns. ErrSessionNotFound means the id is no
	// live tab session on this machine.
	Enqueue(ctx context.Context, sessionID string, request InboxRequest) (InboxItem, bool, error)
	// Inbox returns every item the session retains, oldest first.
	Inbox(ctx context.Context, sessionID string) ([]InboxItem, error)
	// Drain waits until the running deliveries have stopped, at most for the given
	// time. They stop on their own once the daemon's context is done; ending the
	// process earlier could leave a session's terminal at the wrong size.
	Drain(limit time.Duration)
	// Sweep settles what a deadline or an ended session decides and starts a
	// delivery for every session that is owed one. It does not wait for them.
	Sweep(ctx context.Context)
}

// TabRegistry is the part of the session registry the inbox needs.
type TabRegistry interface {
	Live(ctx context.Context) ([]RegistryEntry, error)
}

// TabTerminal is the terminal one session runs in.
type TabTerminal interface {
	// Screen returns the drawn screen with its escape sequences.
	Screen(ctx context.Context) (string, error)
	// Type sends text as key presses, and nothing after it.
	Type(ctx context.Context, text string) error
}

// TabTerminals finds the terminal of a session.
type TabTerminals interface {
	Resolve(ctx context.Context, sessionID string) (TabTerminal, error)
}

// TabInboxTiming is how long a delivery waits. A zero wait reads once.
type TabInboxTiming struct {
	// Poll is the pause between two readings.
	Poll time.Duration
	// Draw is how long typed text may take to show in the input box.
	Draw time.Duration
	// Piece is the pause after each piece of typed text.
	Piece time.Duration
	// Enter is how long a pressed Enter may take before the box is looked at again.
	Enter time.Duration
	// Proof is how long the transcript may take to show a submitted message.
	Proof time.Duration
	// Gone is how long a session may be missing from the registry before its
	// items end.
	Gone time.Duration
}

// DefaultTabInboxTiming returns the waits the daemon uses.
func DefaultTabInboxTiming() TabInboxTiming {
	return TabInboxTiming{
		Poll:  250 * time.Millisecond,
		Draw:  3 * time.Second,
		Piece: 30 * time.Millisecond,
		Enter: 3 * time.Second,
		// Claude Code writes its transcript late: attention-controller saw a turn
		// that was still missing 69 s after it had started. Giving up early would
		// call a delivered message unproven.
		Proof: 3 * time.Minute,
		// Long enough for a session that is closed and resumed under a new process.
		Gone: 5 * time.Minute,
	}
}

// tabInboxRetention is how long a file is kept once all its items are settled.
const tabInboxRetention = 7 * 24 * time.Hour

// enterKeyPress submits the input box. It is always sent on its own: in one burst
// with the text the TUI swallows it.
const enterKeyPress = "\r"

// backspaceKey deletes one character of the input box. It takes typed text that
// was never submitted back out of the box.
const backspaceKey = "\x7f"

// tabPieceRunes is how much text is typed at once. Claude Code 2.1.358 took bursts
// of 64, 150 and 400 characters as typing and the 1911 of a whole message as a paste.
const tabPieceRunes = 150

// A message has to fit into the visible input box: text that scrolled out of it
// cannot be compared before Enter, and might hide what a person typed.
const (
	tabTextMaxRunes = 2000
	tabTextMaxLines = 15
)

// tabEnterAttempts bounds how often Enter is pressed for one item in one run. The
// TUI sometimes swallows it.
const tabEnterAttempts = 3

// The reasons an item carries. None quotes the screen: it may show a person's
// draft, and an item is readable by every caller.
const (
	tabReasonDraft        = "the input box holds text the daemon did not type"
	tabReasonMenu         = "a menu or dialog is open in the session"
	tabReasonTurn         = "a slash command waits until the running turn is over"
	tabReasonMenuTyping   = "a menu or dialog opened while the text was being typed"
	tabReasonStatusTyping = "the session's status could not be read while the text was being typed"
	tabReasonStillInBox   = "Enter was pressed, but later the text was in the input box again; Enter was not pressed a second time"
	tabReasonMaybeSent    = "the typed text is gone from the input box; waiting whether the transcript shows it"
	tabReasonMaybeQueued  = "Enter was pressed and the session is in a turn; the transcript may show the message when it is over"
	tabReasonTwin         = "an identical message before this one is still in the session's queue"
	tabReasonNoBox        = "the screen shows no input box"
	tabReasonNotLive      = "the input box is not drawn at the bottom of the screen"
	tabReasonTakenBack    = "taken back from the queue into the input box by the person at the keyboard"
	tabReasonNotDrawn     = "the text was typed but never showed in the input box; Enter was not pressed"
	tabReasonNotAlone     = "the text was typed but the input box holds something else; Enter was not pressed and nothing was deleted"
	tabReasonNoProof      = "Enter was pressed but the transcript never showed the message"
	tabReasonEnded        = "typing had started when the session ended, and the transcript never showed the message"
	tabReasonNoOffset     = "typing had started, but the saved item does not say where in the transcript to look for it"
	tabReasonPastExpiry   = "the deadline passed after typing had started and the transcript never showed the message"
)

// errTabItemMoved stops a delivery whose item was settled, or ran out of time,
// since the delivery last looked at it.
var errTabItemMoved = stderrors.New("inbox item is no longer waiting")

// NewTabInbox creates a TabInbox. ctx is the daemon's lifetime: deliveries run on
// it, not on the request that recorded the item. locks must be the set every
// other writer of these sessions uses.
func NewTabInbox(
	ctx context.Context,
	store TabInboxStore,
	registry TabRegistry,
	terminals TabTerminals,
	transcripts TabTranscripts,
	locks *SessionLocks,
	now libtime.CurrentDateTimeGetter,
	timing TabInboxTiming,
) TabInbox {
	return &tabInbox{
		ctx:         ctx,
		store:       store,
		registry:    registry,
		terminals:   terminals,
		transcripts: transcripts,
		locks:       locks,
		now:         now,
		timing:      timing,
		queues:      map[string]*tabQueue{},
	}
}

type tabInbox struct {
	ctx         context.Context
	store       TabInboxStore
	registry    TabRegistry
	terminals   TabTerminals
	transcripts TabTranscripts
	locks       *SessionLocks
	now         libtime.CurrentDateTimeGetter
	timing      TabInboxTiming

	// background counts the running deliveries. stopping guards the count: none may
	// be added once Drain waits for it to reach zero.
	background sync.WaitGroup
	stopping   sync.Mutex
	stopped    bool

	mutex  sync.Mutex
	queues map[string]*tabQueue
}

// tabQueue is one session's items and its one delivery.
type tabQueue struct {
	sessionID string

	mutex  sync.Mutex
	loaded bool
	// items is what is on disk. It changes only after a successful save.
	items []InboxItem
	// running is set while a delivery works on this session, again when another
	// one was asked for meanwhile.
	running bool
	again   bool
	// goneSince is since when the session is missing from the registry.
	goneSince *libtime.DateTime

	// turns is how far each delivered item was followed. Only the running delivery
	// touches it.
	turns map[string]TabTurn
}

func (t *tabInbox) Enqueue(
	ctx context.Context,
	sessionID string,
	request InboxRequest,
) (InboxItem, bool, error) {
	if err := t.requireLiveTab(ctx, sessionID); err != nil {
		return InboxItem{}, false, err
	}
	item, err := newInboxItem(ctx, request, t.now.Now())
	if err != nil {
		return InboxItem{}, false, err
	}
	if err := validateTabText(ctx, item.Text); err != nil {
		return InboxItem{}, false, err
	}
	var stored InboxItem
	var deduplicated bool
	queue := t.queue(sessionID)
	if err := t.update(ctx, queue, func(items []InboxItem) ([]InboxItem, bool, error) {
		updated, accepted, repeated, err := acceptInboxItem(ctx, sessionID, items, item)
		stored, deduplicated = accepted, repeated
		return updated, !repeated, err
	}); err != nil {
		return InboxItem{}, false, err
	}
	t.deliver(queue)
	return stored, deduplicated, nil
}

// Inbox also answers for a tab that is gone but still has items, so a caller can
// read what became of them.
func (t *tabInbox) Inbox(ctx context.Context, sessionID string) ([]InboxItem, error) {
	notFound := t.requireLiveTab(ctx, sessionID)
	if notFound != nil {
		known, err := t.store.Sessions(ctx)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(known, sessionID) {
			return nil, notFound
		}
	}
	return t.items(ctx, t.queue(sessionID))
}

// validateTabText refuses text that key presses would not deliver as this one
// message. A line break has its own key, see tabTextPieces. Any other control
// character is a command to the terminal.
//
// The other two are the input box's own prefixes. It ignores leading spaces, so
// ` /exit` would run a command that newInboxItem took for a message and never
// checked against the allowlist, and `!` runs the rest as a shell command.
func validateTabText(ctx context.Context, text string) error {
	if strings.ContainsFunc(text, func(r rune) bool { return r != '\n' && unicode.IsControl(r) }) {
		return errors.Wrapf(ctx, ErrInvalidInboxRequest,
			"a message to a tab session must not contain control characters other than line breaks")
	}
	if utf8.RuneCountInString(text) > tabTextMaxRunes || strings.Count(text, "\n") >= tabTextMaxLines {
		return errors.Wrapf(ctx, ErrInvalidInboxRequest,
			"a message to a tab session must have at most %d characters and %d lines",
			tabTextMaxRunes, tabTextMaxLines)
	}
	typed := strings.TrimSpace(text)
	if strings.HasSuffix(typed, "\\") {
		return errors.Wrapf(ctx, ErrInvalidInboxRequest,
			"a message to a tab session must not end in a backslash, Enter would then add a line")
	}
	if strings.HasPrefix(typed, "!") {
		return errors.Wrapf(ctx, ErrInvalidInboxRequest,
			"a message to a tab session must not start with '!', the session would run it in a shell")
	}
	if strings.HasPrefix(typed, "/") && !strings.HasPrefix(text, "/") {
		return errors.Wrapf(ctx, ErrInvalidInboxRequest,
			"a slash command to a tab session must not start with a space")
	}
	return nil
}

func (t *tabInbox) Drain(limit time.Duration) {
	t.stopping.Lock()
	t.stopped = true
	t.stopping.Unlock()
	ended := make(chan struct{})
	go func() {
		t.background.Wait()
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(limit):
		glog.Warningf("tab deliveries still running after %s", limit)
	}
}

func (t *tabInbox) requireLiveTab(ctx context.Context, sessionID string) error {
	return requireLiveTab(ctx, t.registry, sessionID)
}

func requireLiveTab(ctx context.Context, registry TabRegistry, sessionID string) error {
	live, err := liveTabs(ctx, registry)
	if err != nil {
		return err
	}
	if !live[sessionID] {
		return errors.Wrapf(ctx, ErrSessionNotFound, "session %q is no live tab session", sessionID)
	}
	return nil
}

// inTurn reports whether a session of this status is working on a turn. `shell` is a
// session at its prompt with a background command running, and an empty status one
// that is just starting.
func inTurn(status string) bool {
	return status != "idle" && status != "shell"
}

// status returns the session's registry status, read past the registry's cache: it
// decides whether a key may be pressed.
func (t *tabInbox) status(ctx context.Context, sessionID string) (string, error) {
	read := t.registry.Live
	if registry, ok := t.registry.(SessionRegistry); ok {
		read = func(ctx context.Context) ([]RegistryEntry, error) { return LiveFresh(ctx, registry) }
	}
	entries, err := read(ctx)
	if err != nil {
		return "", errors.Wrap(ctx, err, "read session registry failed")
	}
	for _, entry := range entries {
		if entry.SessionID == sessionID {
			return entry.Status, nil
		}
	}
	return "", errors.Wrapf(ctx, ErrSessionNotFound, "session %q is not registered", sessionID)
}

func liveTabs(ctx context.Context, registry TabRegistry) (map[string]bool, error) {
	entries, err := registry.Live(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read session registry failed")
	}
	live := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if entry.Entrypoint == "cli" {
			live[entry.SessionID] = true
		}
	}
	return live, nil
}

func (t *tabInbox) Sweep(ctx context.Context) {
	sessionIDs, err := t.store.Sessions(ctx)
	if err != nil {
		glog.Warningf("sweep tab inboxes failed: %v", err)
		return
	}
	if len(sessionIDs) == 0 {
		return
	}
	// A registry that cannot be read says nothing about any session, so nothing is
	// ended on it. Deliveries still start and find out for themselves.
	live, err := liveTabs(ctx, t.registry)
	if err != nil {
		glog.Warningf("sweep tab inboxes without the registry: %v", err)
	}
	for _, sessionID := range sessionIDs {
		if ctx.Err() != nil {
			return
		}
		queue := t.queue(sessionID)
		ended := live != nil && queue.stayedGone(live[sessionID], t.now.Now(), t.timing.Gone)
		if err := t.settle(ctx, queue, ended); err != nil {
			glog.Warningf("settle tab inbox of %s failed: %v", sessionID, err)
			continue
		}
		t.deliver(queue)
	}
}

// stayedGone records one reading of the registry, and reports whether the session
// has now been missing for the whole grace period. A session that is closed and
// resumed is missing for a moment and keeps its items.
func (q *tabQueue) stayedGone(live bool, now libtime.DateTime, grace time.Duration) bool {
	q.mutex.Lock()
	defer q.mutex.Unlock()
	if live {
		q.goneSince = nil
		return false
	}
	if q.goneSince == nil {
		q.goneSince = now.Ptr()
	}
	return now.Sub(*q.goneSince) >= libtime.Duration(grace)
}

// settle applies what needs no terminal: deadlines, the end of the session, and
// the removal of an old file.
func (t *tabInbox) settle(ctx context.Context, queue *tabQueue, ended bool) error {
	now := t.now.Now()
	if err := t.update(ctx, queue, func(items []InboxItem) ([]InboxItem, bool, error) {
		changed := expireInboxItems(items, now)
		if ended {
			changed = endInboxItems(items, now) || changed
		}
		return trimInboxItems(items), changed, nil
	}); err != nil {
		return err
	}
	queue.mutex.Lock()
	defer queue.mutex.Unlock()
	for _, item := range queue.items {
		if !item.State.Terminal() || item.ClosedAt == nil ||
			now.Sub(*item.ClosedAt) < libtime.Duration(tabInboxRetention) {
			return nil
		}
	}
	if err := t.store.Remove(ctx, queue.sessionID); err != nil {
		return err
	}
	queue.items = nil
	return nil
}

// endInboxItems settles every item of a session that is gone, in place.
func endInboxItems(items []InboxItem, now libtime.DateTime) bool {
	changed := false
	for index := range items {
		item := &items[index]
		if item.State.Terminal() {
			continue
		}
		item.Reason = ""
		if item.State == DeliveredInboxItemState {
			item.Reason = inboxReasonCloseUnobserved
		}
		if item.State == AcceptedInboxItemState && item.WriteStartedAt != nil {
			// Keys were sent, so it may have arrived and must not be sent again.
			item.State, item.Reason, item.ClosedAt = UnprovenInboxItemState, tabReasonEnded, now.Ptr()
			changed = true
			continue
		}
		item.State = SessionEndedInboxItemState
		item.ClosedAt = now.Ptr()
		changed = true
	}
	return changed
}

func (t *tabInbox) queue(sessionID string) *tabQueue {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	queue, ok := t.queues[sessionID]
	if !ok {
		queue = &tabQueue{sessionID: sessionID, turns: map[string]TabTurn{}}
		t.queues[sessionID] = queue
	}
	return queue
}

// items returns a copy of the session's items.
func (t *tabInbox) items(ctx context.Context, queue *tabQueue) ([]InboxItem, error) {
	queue.mutex.Lock()
	defer queue.mutex.Unlock()
	if err := t.loadLocked(ctx, queue); err != nil {
		return nil, err
	}
	return append([]InboxItem{}, queue.items...), nil
}

// loadLocked reads the session's file once. The caller holds queue.mutex.
func (t *tabInbox) loadLocked(ctx context.Context, queue *tabQueue) error {
	if queue.loaded {
		return nil
	}
	items, err := t.store.Load(ctx, queue.sessionID)
	if err != nil {
		return err
	}
	queue.items = items
	queue.loaded = true
	return nil
}

// update changes the session's items on disk first and in memory after it, so
// what this process believes is never ahead of what a successor would read.
// change gets a copy and reports whether it changed anything.
func (t *tabInbox) update(
	ctx context.Context,
	queue *tabQueue,
	change func(items []InboxItem) (updated []InboxItem, changed bool, err error),
) error {
	queue.mutex.Lock()
	defer queue.mutex.Unlock()
	if err := t.loadLocked(ctx, queue); err != nil {
		return err
	}
	updated, changed, err := change(append([]InboxItem{}, queue.items...))
	if err != nil || !changed {
		return err
	}
	if err := t.store.Save(ctx, queue.sessionID, updated); err != nil {
		return err
	}
	queue.items = updated
	return nil
}

// begin counts one more delivery, or reports false once the daemon is stopping.
func (t *tabInbox) begin() bool {
	t.stopping.Lock()
	defer t.stopping.Unlock()
	if t.stopped {
		return false
	}
	t.background.Add(1)
	return true
}

// deliver starts the session's delivery unless one is running. Each session has
// its own, so a slow one holds up nobody else. While the daemon is stopping, the
// items stay on disk for the next one.
func (t *tabInbox) deliver(queue *tabQueue) {
	queue.mutex.Lock()
	defer queue.mutex.Unlock()
	if queue.running {
		queue.again = true
		return
	}
	if !t.begin() {
		return
	}
	queue.running = true
	if err := run.NewBackgroundRunner(t.ctx).Run(func(ctx context.Context) error {
		defer t.background.Done()
		for {
			t.work(ctx, queue)
			if !queue.another(ctx) {
				return nil
			}
		}
	}); err != nil {
		queue.running = false
		t.background.Done()
		glog.Warningf("start delivery for %s failed: %v", queue.sessionID, err)
	}
}

// another reports whether the delivery has to run once more, and ends it if not.
func (q *tabQueue) another(ctx context.Context) bool {
	q.mutex.Lock()
	defer q.mutex.Unlock()
	q.running = q.again && ctx.Err() == nil
	q.again = false
	return q.running
}

// work follows the delivered items, then delivers the waiting ones in order until
// one has to wait.
func (t *tabInbox) work(ctx context.Context, queue *tabQueue) {
	t.follow(ctx, queue)
	for ctx.Err() == nil {
		// ⚠️ Leftover text from an item that ended without a submit is taken out
		// BEFORE the next item, not only on an empty queue: the box is not empty
		// while the text is there, so a queued answer behind it would wait and
		// expire (measured 2026-12-31).
		if !t.clearLeftover(ctx, queue) {
			return
		}
		item, ok := queue.next()
		if !ok {
			return
		}
		release, ok := t.locks.TryAcquire(queue.sessionID)
		if !ok {
			return
		}
		delivery := &tabDelivery{inbox: t, queue: queue, item: item}
		if item.WriteStartedAt == nil && t.twinQueued(ctx, queue, item) {
			// The transcript entry of the first would be taken for the second's.
			delivery.wait(ctx, tabReasonTwin)
			release()
			return
		}
		settled := delivery.run(ctx)
		release()
		if !settled {
			return
		}
	}
}

// twinQueued reports whether an earlier item with the same text was delivered but
// not yet taken into a turn.
func (t *tabInbox) twinQueued(ctx context.Context, queue *tabQueue, item InboxItem) bool {
	items, err := t.items(ctx, queue)
	if err != nil {
		return true
	}
	twins := slices.DeleteFunc(items, func(other InboxItem) bool {
		return other.ID == item.ID || other.State != DeliveredInboxItemState || !sameTabText(other.Text, item.Text)
	})
	if len(twins) == 0 {
		return false
	}
	t.follow(ctx, queue)
	return slices.ContainsFunc(twins, func(twin InboxItem) bool {
		turn := queue.turns[twin.ID]
		return !turn.Taken && !turn.TakenBack
	})
}

// next returns the oldest item that waits for its delivery.
func (q *tabQueue) next() (InboxItem, bool) {
	q.mutex.Lock()
	defer q.mutex.Unlock()
	for _, item := range q.items {
		if item.State == AcceptedInboxItemState {
			return item, true
		}
	}
	return InboxItem{}, false
}

// leftover returns the oldest item that ended unproven after it typed its text,
// so the text can be taken out of the input box.
//
// ⚠️ Only `unproven` can be leftover text. A `ran` item was proven in the
// transcript: its text was submitted — by the inbox or by the person pressing
// Enter at the keyboard, which leaves `submitted_at` empty — and the box is
// already free of it. Treating that item as leftover would read the person's
// next draft as its own and block the queue. `expired` was never typed and
// `session-ended` has no box left.
func (q *tabQueue) leftover() (InboxItem, bool) {
	q.mutex.Lock()
	defer q.mutex.Unlock()
	for _, item := range q.items {
		if item.State == UnprovenInboxItemState && item.WriteStartedAt != nil &&
			item.SubmittedAt == nil && item.ClearedAt == nil {
			return item, true
		}
	}
	return InboxItem{}, false
}

// clearLeftover takes the typed text of an item that ended without a submit out
// of the input box. An unsent command left there reads as a person's draft and
// holds back every later message of the session.
// It reports whether there is no leftover text left to clear: false when the
// session is locked, the box could not be read, or the removal failed or did not
// finish. ⚠️ cleared_at is recorded only when the removal really happened, so a
// failed or partial removal is tried again instead of reading as cleared.
func (t *tabInbox) clearLeftover(ctx context.Context, queue *tabQueue) bool {
	item, ok := queue.leftover()
	if !ok {
		return true
	}
	release, ok := t.locks.TryAcquire(queue.sessionID)
	if !ok {
		return false
	}
	defer release()
	delivery := &tabDelivery{inbox: t, queue: queue, item: item}
	if !delivery.leave(ctx) {
		return false
	}
	now := t.now.Now()
	if err := t.stamp(ctx, queue, item.ID, func(item *InboxItem) {
		item.ClearedAt = now.Ptr()
	}); err != nil {
		glog.Warningf("recording the cleared text of inbox item %s failed: %v", item.ID, err)
		return false
	}
	return true
}

// stamp changes one item in place, whatever its state: a leftover item is
// already terminal, so the ordinary change path refuses it.
func (t *tabInbox) stamp(
	ctx context.Context,
	queue *tabQueue,
	itemID string,
	change func(item *InboxItem),
) error {
	return t.update(ctx, queue, func(items []InboxItem) ([]InboxItem, bool, error) {
		for index := range items {
			if items[index].ID == itemID {
				change(&items[index])
				return items, true, nil
			}
		}
		return items, false, nil
	})
}

// follow looks up what became of the delivered items.
func (t *tabInbox) follow(ctx context.Context, queue *tabQueue) {
	items, err := t.items(ctx, queue)
	if err != nil {
		glog.Warningf("read tab inbox of %s failed: %v", queue.sessionID, err)
		return
	}
	turns := map[string]TabTurn{}
	for _, item := range items {
		if ctx.Err() != nil {
			return
		}
		if item.State != DeliveredInboxItemState || item.TranscriptOffset == nil {
			continue
		}
		turn, ok := queue.turns[item.ID]
		if !ok {
			turn = TabTurn{Offset: *item.TranscriptOffset}
		}
		if !turn.TakenBack && !turn.Ended {
			turn, err = t.transcripts.Follow(ctx, queue.sessionID, turn, item.Text)
			if err != nil {
				glog.V(2).Infof("follow inbox item %s failed: %v", item.ID, err)
			}
		}
		turns[item.ID] = turn
		t.recordTurn(ctx, queue, item, turn)
	}
	queue.turns = turns
}

// recordTurn writes what follow found into the item.
func (t *tabInbox) recordTurn(ctx context.Context, queue *tabQueue, item InboxItem, turn TabTurn) {
	reason := item.Reason
	if turn.TakenBack {
		reason = tabReasonTakenBack
	}
	if !turn.Ended && reason == item.Reason {
		return
	}
	closedAt := turn.EndedAt
	if closedAt == nil {
		closedAt = t.now.Now().Ptr()
	}
	if _, err := t.change(ctx, queue, item.ID, func(item *InboxItem) error {
		item.Reason = reason
		if turn.Ended {
			item.State = RanInboxItemState
			item.ClosedAt = closedAt
		}
		return nil
	}); err != nil {
		glog.Warningf("record the turn of inbox item %s failed: %v", item.ID, err)
	}
}

// change saves a change to one item that is not settled yet.
func (t *tabInbox) change(
	ctx context.Context,
	queue *tabQueue,
	itemID string,
	change func(item *InboxItem) error,
) (InboxItem, error) {
	var changed InboxItem
	err := t.update(ctx, queue, func(items []InboxItem) ([]InboxItem, bool, error) {
		for index := range items {
			item := &items[index]
			if item.ID != itemID || item.State.Terminal() {
				continue
			}
			if err := change(item); err != nil {
				return nil, false, err
			}
			changed = *item
			return trimInboxItems(items), true, nil
		}
		return nil, false, errTabItemMoved
	})
	return changed, err
}
