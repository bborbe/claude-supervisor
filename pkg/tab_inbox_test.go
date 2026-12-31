// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	otherTabSessionID = "99999999-2222-4333-8444-555555555555"
	enterKey          = "\r"
)

// fakeTab behaves like a Claude Code tab as far as the inbox can tell: an input
// box drawn on a screen, and a transcript it writes itself. It knows nothing of
// the inbox, so a spec sees what a wrong key would really do.
// textlessEnqueueEntry is what Claude Code mostly writes for a queued message.
const textlessEnqueueEntry = `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-29T10:00:01Z"}`

type fakeTab struct {
	mutex      sync.Mutex
	transcript string
	box        string
	menu       bool
	// busy makes a submitted message go into the queue.
	busy bool
	// list draws the slash-command list under the box while the box holds a slash
	// command.
	list bool
	// shortClear removes only half of a backspace burst: a removal that stops
	// halfway.
	shortClear bool
	// wrap draws the box text over rows of this many runes, the way a terminal
	// wraps a long line.
	wrap int
	// notLive draws the box without its rule and panel under it.
	notLive bool
	// keys is every key press received, one entry per call.
	keys []string
	// The ways a real session fails.
	losesText     bool
	swallowsEnter bool
	recordsAs     func(text string) []string
	typeError     error
	// afterText runs once the text is in the box, before anybody can read it.
	afterText func(tab *fakeTab)
	// afterEnter runs once an Enter was handled.
	afterEnter func(tab *fakeTab)
	// gate, when set, holds every reading of the screen until it is closed.
	gate chan struct{}
}

func (f *fakeTab) Screen(ctx context.Context) (string, error) {
	f.mutex.Lock()
	gate := f.gate
	f.mutex.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if f.menu {
		return "Do you want to proceed?\n❯ 1. Yes\n  2. No\n", nil
	}
	if f.list && strings.HasPrefix(f.box, "/") {
		// Claude Code opens its slash-command list under the input box while a
		// command is typed; captured from pane 244 on 2026-12-31.
		return "output\n❯" + composerNBSP + f.box + "\n" + composerListPanel, nil
	}
	if f.notLive {
		// A screen where the input box is not at the bottom: the box is drawn,
		// but its rule and panel are not under it.
		return "output\n❯" + composerNBSP + wrapBox(f.box, f.wrap) + "\nstill writing output\n", nil
	}
	return "output\n❯" + composerNBSP + wrapBox(f.box, f.wrap) + "\n" + composerPanel, nil
}

// wrapBox draws the box text the way Claude Code wraps it: at most width runes a
// row, broken at a space, and the space it wraps at is not drawn — the one space
// a terminal drops where it wraps.
func wrapBox(text string, width int) string {
	if width <= 0 {
		return strings.ReplaceAll(text, "\n", "\n  ")
	}
	runes := []rune(text)
	var rows []string
	for len(runes) > width {
		cut := width
		for i := width; i > 0; i-- {
			if runes[i] == ' ' {
				cut = i
				break
			}
		}
		rows = append(rows, string(runes[:cut]))
		runes = runes[cut:]
		for len(runes) > 0 && runes[0] == ' ' {
			runes = runes[1:]
		}
	}
	rows = append(rows, string(runes))
	return strings.Join(rows, "\n  ")
}

func (f *fakeTab) Type(_ context.Context, text string) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.keys = append(f.keys, text)
	if f.typeError != nil {
		return f.typeError
	}
	if text != enterKey {
		if !f.losesText {
			deletes := 0
			for _, r := range text {
				if r == rune(backspaceKey[0]) {
					deletes++
				}
			}
			if f.shortClear && deletes > 0 {
				deletes /= 2
				text = strings.Repeat(backspaceKey, deletes)
			}
			for _, r := range text {
				if r == rune(backspaceKey[0]) {
					if runes := []rune(f.box); len(runes) > 0 {
						f.box = string(runes[:len(runes)-1])
					}
					continue
				}
				f.box += string(r)
			}
		}
		if f.afterText != nil {
			f.afterText(f)
		}
		return nil
	}
	if f.afterEnter != nil {
		defer f.afterEnter(f)
	}
	if f.swallowsEnter || f.box == "" {
		return nil
	}
	submitted := f.box
	f.box = ""
	switch {
	case f.recordsAs != nil:
		appendEntries(f.transcript, f.recordsAs(submitted)...)
	case strings.HasPrefix(submitted, "/"):
		name, arguments, _ := strings.Cut(submitted, " ")
		appendEntries(f.transcript, commandEntry(name, arguments))
	case f.busy:
		appendEntries(f.transcript, enqueueEntry(submitted))
	default:
		appendEntries(f.transcript, userEntry(submitted))
	}
	return nil
}

func (f *fakeTab) set(change func(tab *fakeTab)) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	change(f)
}

func (f *fakeTab) pressed() []string {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return slices.Clone(f.keys)
}

func (f *fakeTab) draft() string {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return f.box
}

type fakeTabTerminals map[string]*fakeTab

func (f fakeTabTerminals) Resolve(_ context.Context, sessionID string) (TabTerminal, error) {
	if tab, ok := f[sessionID]; ok {
		return tab, nil
	}
	return nil, stderrors.New("no terminal")
}

type fakeTabRegistry struct {
	mutex   sync.Mutex
	entries []RegistryEntry
	err     error
	// failures is how many of the next readings miss every session.
	failures int
}

func (f *fakeTabRegistry) failNext(readings int) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.failures = readings
}

func (f *fakeTabRegistry) Live(context.Context) ([]RegistryEntry, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if f.failures > 0 {
		f.failures--
		return nil, nil
	}
	return slices.Clone(f.entries), f.err
}

func (f *fakeTabRegistry) set(err error, entries ...RegistryEntry) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.err, f.entries = err, entries
}

// failingTabStore refuses the saves a spec names.
type failingTabStore struct {
	TabInboxStore
	mutex  sync.Mutex
	refuse func(items []InboxItem) bool
}

func (f *failingTabStore) Save(ctx context.Context, sessionID string, items []InboxItem) error {
	f.mutex.Lock()
	refuse := f.refuse
	f.mutex.Unlock()
	if refuse != nil && refuse(items) {
		return stderrors.New("disk full")
	}
	return f.TabInboxStore.Save(ctx, sessionID, items)
}

func (f *failingTabStore) set(refuse func(items []InboxItem) bool) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.refuse = refuse
}

type tabFixture struct {
	projects string
	tab      *fakeTab
	other    *fakeTab
	registry *fakeTabRegistry
	store    *failingTabStore
	locks    *SessionLocks
	clock    libtime.CurrentDateTime
	inbox    *tabInbox
	cancel   context.CancelFunc
}

func newTabFixture() *tabFixture {
	clock := libtime.NewCurrentDateTime()
	clock.SetNow(libtime.DateTime(time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)))
	dir := ginkgo.GinkgoT().TempDir()
	projects := filepath.Join(dir, "projects")
	f := &tabFixture{
		projects: projects,
		tab:      &fakeTab{transcript: filepath.Join(projects, "-work", tabSessionID+".jsonl")},
		other:    &fakeTab{transcript: filepath.Join(projects, "-work", otherTabSessionID+".jsonl")},
		registry: &fakeTabRegistry{},
		store:    &failingTabStore{TabInboxStore: NewTabInboxStore(filepath.Join(dir, "tab-inbox"))},
		locks:    NewSessionLocks(),
		clock:    clock,
	}
	f.registry.set(nil,
		RegistryEntry{PID: 1, SessionID: tabSessionID, Entrypoint: "cli", Status: "idle"},
		RegistryEntry{PID: 2, SessionID: otherTabSessionID, Entrypoint: "cli", Status: "idle"},
		RegistryEntry{PID: 3, SessionID: "33333333-2222-4333-8444-555555555555", Entrypoint: "sdk-cli"},
	)
	f.restart()
	ginkgo.DeferCleanup(func() {
		f.cancel()
		f.inbox.background.Wait()
	})
	return f
}

// restart replaces the inbox with one that knows only what is on disk.
func (f *tabFixture) restart() {
	if f.inbox != nil {
		f.cancel()
		f.inbox.background.Wait()
	}
	ctx, cancel := context.WithCancel(context.Background())
	f.cancel = cancel
	inbox, ok := NewTabInbox(
		ctx, f.store, f.registry,
		fakeTabTerminals{tabSessionID: f.tab, otherTabSessionID: f.other},
		NewTabTranscripts(f.projects), f.locks, f.clock,
		TabInboxTiming{Gone: 5 * time.Minute},
	).(*tabInbox)
	gomega.Expect(ok).To(gomega.BeTrue())
	f.inbox = inbox
}

func (f *tabFixture) post(request InboxRequest) (InboxItem, bool, error) {
	item, deduplicated, err := f.inbox.Enqueue(context.Background(), tabSessionID, request)
	f.inbox.background.Wait()
	return item, deduplicated, err
}

func (f *tabFixture) enqueue(text string) InboxItem {
	item, deduplicated, err := f.post(InboxRequest{Text: text})
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(deduplicated).To(gomega.BeFalse())
	return item
}

func (f *tabFixture) sweep() {
	f.inbox.Sweep(context.Background())
	f.inbox.background.Wait()
}

func (f *tabFixture) advance(duration time.Duration) {
	f.clock.SetNow(f.clock.Now().Add(libtime.Duration(duration)))
}

func (f *tabFixture) items(sessionID string) []InboxItem {
	items, err := f.inbox.Inbox(context.Background(), sessionID)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return items
}

func (f *tabFixture) item(id string) InboxItem {
	for _, item := range f.items(tabSessionID) {
		if item.ID == id {
			return item
		}
	}
	return InboxItem{}
}

// saved is what a successor would read.
func (f *tabFixture) saved() []InboxItem {
	items, err := f.store.Load(context.Background(), tabSessionID)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return items
}

func (f *tabFixture) recorded(text string) int {
	transcripts := NewTabTranscripts(f.projects)
	count := 0
	offset := int64(0)
	for {
		proof, next, err := transcripts.Find(context.Background(), tabSessionID, offset, text)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		if proof == nil {
			return count
		}
		count++
		offset = next
	}
}

var _ = ginkgo.Describe("TabInbox accepting", func() {
	var (
		ctx context.Context
		f   *tabFixture
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		f = newTabFixture()
	})

	ginkgo.It("answers with an accepted item that is already on disk", func() {
		f.tab.set(func(tab *fakeTab) { tab.gate = make(chan struct{}) })
		item, deduplicated, err := f.inbox.Enqueue(ctx, tabSessionID, InboxRequest{Text: "hello", AnswerID: "a"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(deduplicated).To(gomega.BeFalse())
		gomega.Expect(item.State).To(gomega.Equal(AcceptedInboxItemState))
		gomega.Expect(item.Kind).To(gomega.Equal(MessageInboxItemKind))
		gomega.Expect(item.ExpiresAt).To(gomega.Equal(f.clock.Now().Add(libtime.Duration(time.Hour))))
		saved := f.saved()
		gomega.Expect(saved).To(gomega.HaveLen(1))
		gomega.Expect(saved[0].ID).To(gomega.Equal(item.ID))
		f.cancel()
	})

	ginkgo.It("records nothing when the item cannot be saved", func() {
		f.store.set(func([]InboxItem) bool { return true })
		_, _, err := f.post(InboxRequest{Text: "hello"})
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(f.items(tabSessionID)).To(gomega.BeEmpty())
		gomega.Expect(f.tab.pressed()).To(gomega.BeEmpty())
	})

	ginkgo.DescribeTable("does not know a session that is no live tab on this machine",
		func(sessionID string) {
			_, _, err := f.inbox.Enqueue(ctx, sessionID, InboxRequest{Text: "hello"})
			gomega.Expect(stderrors.Is(err, ErrSessionNotFound)).To(gomega.BeTrue())
			_, err = f.inbox.Inbox(ctx, sessionID)
			gomega.Expect(stderrors.Is(err, ErrSessionNotFound)).To(gomega.BeTrue())
		},
		ginkgo.Entry("an id nobody knows", "44444444-2222-4333-8444-555555555555"),
		ginkgo.Entry("a headless session of another daemon", "33333333-2222-4333-8444-555555555555"),
		ginkgo.Entry("a path", "../"+tabSessionID),
	)

	ginkgo.It("does not report an unreadable registry as an unknown session", func() {
		f.registry.set(stderrors.New("unreadable"))
		_, _, err := f.inbox.Enqueue(ctx, tabSessionID, InboxRequest{Text: "hello"})
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(stderrors.Is(err, ErrSessionNotFound)).To(gomega.BeFalse())
	})

	ginkgo.DescribeTable("refuses what a keyboard would not send as one message",
		func(text string, sentinel error) {
			_, _, err := f.post(InboxRequest{Text: text})
			gomega.Expect(stderrors.Is(err, sentinel)).To(gomega.BeTrue(), "%v", err)
			gomega.Expect(f.items(tabSessionID)).To(gomega.BeEmpty())
			gomega.Expect(f.tab.pressed()).To(gomega.BeEmpty())
		},
		ginkgo.Entry("no text", " ", ErrInvalidInboxRequest),
		ginkgo.Entry("too many characters", strings.Repeat("ä", 2001), ErrInvalidInboxRequest),
		ginkgo.Entry("too many lines", strings.Repeat("a\n", 15)+"a", ErrInvalidInboxRequest),
		ginkgo.Entry("a backslash at the end", "one \\ ", ErrInvalidInboxRequest),
		ginkgo.Entry("a carriage return", "one\rtwo", ErrInvalidInboxRequest),
		ginkgo.Entry("an escape sequence", "one\x1b[A", ErrInvalidInboxRequest),
		ginkgo.Entry("a tab", "one\ttwo", ErrInvalidInboxRequest),
		ginkgo.Entry("Ctrl-C", "\x03", ErrInvalidInboxRequest),
		ginkgo.Entry("shell mode", "!ls", ErrInvalidInboxRequest),
		ginkgo.Entry("shell mode behind a space", " !ls", ErrInvalidInboxRequest),
		ginkgo.Entry("a command behind a space", " /exit", ErrInvalidInboxRequest),
		ginkgo.Entry("a command off the allowlist", "/exit", ErrSlashCommandNotAllowed),
	)

	ginkgo.It("refuses a negative expiry", func() {
		_, _, err := f.post(InboxRequest{Text: "hello", ExpiresIn: -time.Second})
		gomega.Expect(stderrors.Is(err, ErrInvalidInboxRequest)).To(gomega.BeTrue())
	})

	ginkgo.It("refuses the 101st unsettled item and accepts again after one settled", func() {
		f.tab.set(func(tab *fakeTab) { tab.box = "a draft" })
		for index := range InboxMaxPending {
			f.enqueue(fmt.Sprintf("message %d", index))
		}
		_, _, err := f.post(InboxRequest{Text: "one more"})
		gomega.Expect(stderrors.Is(err, ErrInboxFull)).To(gomega.BeTrue())
		gomega.Expect(f.saved()).To(gomega.HaveLen(InboxMaxPending))

		f.advance(61 * time.Minute)
		f.sweep()
		f.enqueue("one more")
	})

	ginkgo.It("collapses the same waiting slash command, but no message and no other command", func() {
		f.tab.set(func(tab *fakeTab) { tab.box = "a draft" })
		first := f.enqueue("/mcp reconnect a")
		again, deduplicated, err := f.post(InboxRequest{Text: "/mcp reconnect a"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(deduplicated).To(gomega.BeTrue())
		gomega.Expect(again.ID).To(gomega.Equal(first.ID))
		f.enqueue("/mcp reconnect b")
		f.enqueue("hello")
		f.enqueue("hello")
		gomega.Expect(f.items(tabSessionID)).To(gomega.HaveLen(4))
	})

	ginkgo.It("delivers a message with an answer id once, however often it is sent", func() {
		request := InboxRequest{Text: "yes", AnswerID: "answer-1"}
		first, _, err := f.post(request)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(f.item(first.ID).State).To(gomega.Equal(DeliveredInboxItemState))
		again, deduplicated, err := f.post(request)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(deduplicated).To(gomega.BeTrue())
		gomega.Expect(again.ID).To(gomega.Equal(first.ID))
		gomega.Expect(f.recorded("yes")).To(gomega.Equal(1))
	})

	ginkgo.It("keeps an answer id with an unproven item, and frees it with an expired one", func() {
		f.tab.set(func(tab *fakeTab) { tab.recordsAs = func(string) []string { return nil } })
		request := InboxRequest{Text: "yes", AnswerID: "answer-1"}
		first, _, err := f.post(request)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(f.item(first.ID).State).To(gomega.Equal(UnprovenInboxItemState))
		_, deduplicated, err := f.post(request)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(deduplicated).To(gomega.BeTrue())

		f.tab.set(func(tab *fakeTab) { tab.recordsAs, tab.box = nil, "a draft" })
		request = InboxRequest{Text: "no", AnswerID: "answer-2"}
		_, _, err = f.post(request)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		f.advance(61 * time.Minute)
		f.sweep()
		_, deduplicated, err = f.post(request)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(deduplicated).To(gomega.BeFalse())
	})

	ginkgo.It("expires an item that was never typed, and never types it afterwards", func() {
		f.tab.set(func(tab *fakeTab) { tab.box = "a draft" })
		item := f.enqueue("hello")
		f.advance(60 * time.Minute)
		f.sweep()
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(AcceptedInboxItemState))
		f.advance(time.Second)
		f.sweep()
		expired := f.item(item.ID)
		gomega.Expect(expired.State).To(gomega.Equal(ExpiredInboxItemState))
		gomega.Expect(expired.ClosedAt).NotTo(gomega.BeNil())
		f.tab.set(func(tab *fakeTab) { tab.box = "" })
		f.sweep()
		gomega.Expect(f.tab.pressed()).To(gomega.BeEmpty())
	})

	ginkgo.It("expires an item even while another writer holds the session", func() {
		release, ok := f.locks.TryAcquire(tabSessionID)
		gomega.Expect(ok).To(gomega.BeTrue())
		defer release()
		item := f.enqueue("hello")
		f.advance(61 * time.Minute)
		f.sweep()
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(ExpiredInboxItemState))
	})
})

var _ = ginkgo.Describe("TabInbox delivering", func() {
	var f *tabFixture

	ginkgo.BeforeEach(func() {
		f = newTabFixture()
	})

	ginkgo.It("types the text, then Enter, and takes the time from the transcript", func() {
		item := f.enqueue("hello world")
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"hello world", enterKey}))
		delivered := f.item(item.ID)
		gomega.Expect(delivered.State).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(delivered.DeliveredAt.Time()).To(gomega.BeTemporally("==",
			time.Date(2026, 12, 29, 10, 0, 1, 500_000_000, time.UTC)))
		gomega.Expect(delivered.Reason).To(gomega.BeEmpty())
		gomega.Expect(f.saved()).To(gomega.Equal(f.items(tabSessionID)))
	})

	ginkgo.It("records how far it is before each key", func() {
		var beforeText, beforeEnter []InboxItem
		f.tab.set(func(tab *fakeTab) {
			tab.afterText = func(*fakeTab) { beforeText = f.saved() }
			tab.recordsAs = func(text string) []string {
				beforeEnter = f.saved()
				return []string{userEntry(text)}
			}
		})
		appendEntries(f.tab.transcript, turnEndEntry)
		f.enqueue("hello")
		gomega.Expect(beforeText[0].WriteStartedAt).NotTo(gomega.BeNil())
		gomega.Expect(*beforeText[0].TranscriptOffset).To(gomega.Equal(int64(len(turnEndEntry) + 1)))
		gomega.Expect(beforeText[0].SubmittedAt).To(gomega.BeNil())
		gomega.Expect(beforeEnter[0].SubmittedAt).NotTo(gomega.BeNil())
		gomega.Expect(beforeEnter[0].State).To(gomega.Equal(AcceptedInboxItemState))
	})

	ginkgo.It("accepts a queue entry as proof when the session is busy", func() {
		f.tab.set(func(tab *fakeTab) { tab.busy = true })
		item := f.enqueue("hello")
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))
	})

	ginkgo.It("delivers a slash command", func() {
		item := f.enqueue("/model opus")
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))
	})

	ginkgo.It("delivers a slash command with the command list open", func() {
		// Measured 2026-12-31: `/compact` typed into pane 269 opened Claude Code's
		// command list under the box, the box stopped reading live, and the command
		// stood in the input line unsent.
		f.tab.set(func(tab *fakeTab) { tab.list = true })
		item := f.enqueue("/compact")
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"/compact", enterKey}))
	})

	ginkgo.It("takes a typed command out of the input line when the item expires", func() {
		f.tab.set(func(tab *fakeTab) {
			tab.afterText = func(tab *fakeTab) { tab.notLive = true }
		})
		item := f.enqueue("/compact")
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(AcceptedInboxItemState))
		gomega.Expect(f.tab.draft()).To(gomega.Equal("/compact"))
		f.advance(61 * time.Minute)
		f.sweep()
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(UnprovenInboxItemState))
		gomega.Expect(f.tab.draft()).To(gomega.BeEmpty())
		gomega.Expect(f.item(item.ID).ClearedAt).NotTo(gomega.BeNil())
	})

	ginkgo.It("clears the leftover text before delivering the next queued item", func() {
		f.tab.set(func(tab *fakeTab) {
			tab.afterText = func(tab *fakeTab) { tab.notLive = true }
		})
		leftover := f.enqueue("/compact")
		gomega.Expect(f.tab.draft()).To(gomega.Equal("/compact"))
		f.advance(61 * time.Minute)

		// An operator answer is queued behind the leftover text, before anything
		// cleared it: the box must be freed first, or the answer expires too.
		f.tab.set(func(tab *fakeTab) {
			tab.notLive = false
			tab.afterText = nil
		})
		answer := f.enqueue("Operator answer, via attention board: confirm [xyz]")
		gomega.Expect(f.item(leftover.ID).State).To(gomega.Equal(UnprovenInboxItemState))
		gomega.Expect(f.item(answer.ID).State).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.tab.draft()).To(gomega.BeEmpty())
	})

	ginkgo.It("retries the removal when the box still holds part of the text", func() {
		f.tab.set(func(tab *fakeTab) {
			tab.afterText = func(tab *fakeTab) { tab.notLive = true }
			tab.shortClear = true
		})
		item := f.enqueue("/compact")
		f.advance(61 * time.Minute)
		f.sweep()
		// The removal stopped halfway: the box holds a prefix of the item's text.
		gomega.Expect(f.item(item.ID).ClearedAt).To(gomega.BeNil())
		gomega.Expect(f.tab.draft()).To(gomega.Equal("/com"))
		f.tab.set(func(tab *fakeTab) { tab.shortClear = false })
		f.sweep()
		gomega.Expect(f.tab.draft()).To(gomega.BeEmpty())
		gomega.Expect(f.item(item.ID).ClearedAt).NotTo(gomega.BeNil())
	})

	ginkgo.It("clears a long wrapped item once it is typed", func() {
		wake := "attention gate: 3bcb151c3a8737fb4f06ecd0f493d167 target=\"fleet\" class=\"routine\": " +
			"Flagged row held as progress-stalled: The Sweep Reader's Delta Covers Task Files Only"
		f.tab.set(func(tab *fakeTab) {
			tab.wrap = 40
			tab.afterText = func(tab *fakeTab) { tab.notLive = true }
		})
		item := f.enqueue(wake)
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(AcceptedInboxItemState))
		f.advance(61 * time.Minute)
		f.sweep()
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(UnprovenInboxItemState))
		gomega.Expect(f.tab.draft()).To(gomega.BeEmpty())
		gomega.Expect(f.item(item.ID).ClearedAt).NotTo(gomega.BeNil())
	})

	ginkgo.It("finishes removing a long wrapped item that stopped halfway", func() {
		answer := "Operator answer, via attention board: confirm [8e1cf01dfdfb859811672ec09a0a18ce] — " +
			"the sweep reader delta covers task files only, so a bucket can move beside a new one"
		f.tab.set(func(tab *fakeTab) {
			tab.wrap = 40
			tab.shortClear = true
			tab.afterText = func(tab *fakeTab) { tab.notLive = true }
		})
		item := f.enqueue(answer)
		f.advance(61 * time.Minute)
		f.sweep()
		// The removal stopped halfway: the box still holds a wrapped prefix.
		gomega.Expect(f.item(item.ID).ClearedAt).To(gomega.BeNil())
		gomega.Expect(f.tab.draft()).NotTo(gomega.BeEmpty())
		f.tab.set(func(tab *fakeTab) { tab.shortClear = false })
		f.sweep()
		gomega.Expect(f.tab.draft()).To(gomega.BeEmpty())
		gomega.Expect(f.item(item.ID).ClearedAt).NotTo(gomega.BeNil())
	})

	ginkgo.It("finishes a removal that stopped right after a word", func() {
		// Half the text is gone and the box ends on a space the terminal does not
		// draw: "hello " is drawn as "hello".
		f.tab.set(func(tab *fakeTab) {
			tab.shortClear = true
			tab.afterText = func(tab *fakeTab) { tab.notLive = true }
		})
		item := f.enqueue("hello world!")
		f.advance(61 * time.Minute)
		f.sweep()
		gomega.Expect(f.tab.draft()).To(gomega.Equal("hello "))
		f.tab.set(func(tab *fakeTab) { tab.shortClear = false })
		f.sweep()
		gomega.Expect(f.tab.draft()).To(gomega.BeEmpty())
		gomega.Expect(f.item(item.ID).ClearedAt).NotTo(gomega.BeNil())
	})

	ginkgo.It("leaves a draft typed after the person submitted the item by hand", func() {
		f.tab.set(func(tab *fakeTab) { tab.afterText = func(tab *fakeTab) { tab.notLive = true } })
		item := f.enqueue("/compact")
		gomega.Expect(f.tab.draft()).To(gomega.Equal("/compact"))

		// The person presses Enter by hand: the command runs and the box empties.
		f.tab.set(func(tab *fakeTab) {
			tab.notLive = false
			tab.afterText = nil
			tab.box = ""
			appendEntries(tab.transcript, commandEntry("/compact", ""))
		})
		f.sweep()
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))

		// The turn the command started ends: the item reads ran.
		appendEntries(f.tab.transcript, turnEndEntry)
		f.sweep()
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(RanInboxItemState))

		// A draft typed afterwards that happens to be a prefix of the old text.
		f.tab.set(func(tab *fakeTab) { tab.box = "/com" })
		f.sweep()
		gomega.Expect(f.tab.draft()).To(gomega.Equal("/com"))
		gomega.Expect(f.item(item.ID).ClearedAt).To(gomega.BeNil())

		// The queue is not blocked: once the box is free the next item is delivered.
		f.tab.set(func(tab *fakeTab) { tab.box = "" })
		next := f.enqueue("hello")
		gomega.Expect(f.item(next.ID).State).To(gomega.Equal(DeliveredInboxItemState))
	})

	ginkgo.It("clears the leftover once the session lock is free", func() {
		f.tab.set(func(tab *fakeTab) { tab.afterText = func(tab *fakeTab) { tab.notLive = true } })
		item := f.enqueue("/compact")
		f.advance(61 * time.Minute)
		release, ok := f.locks.TryAcquire(tabSessionID)
		gomega.Expect(ok).To(gomega.BeTrue())
		f.sweep()
		// Another writer holds the session: the text is left for the next sweep.
		gomega.Expect(f.item(item.ID).ClearedAt).To(gomega.BeNil())
		gomega.Expect(f.tab.draft()).To(gomega.Equal("/compact"))
		release()
		f.sweep()
		gomega.Expect(f.tab.draft()).To(gomega.BeEmpty())
		gomega.Expect(f.item(item.ID).ClearedAt).NotTo(gomega.BeNil())
	})

	ginkgo.It("deletes nothing when the box holds text that is not provably the item's own", func() {
		f.tab.set(func(tab *fakeTab) { tab.afterText = func(tab *fakeTab) { tab.notLive = true } })
		item := f.enqueue("/compact")
		f.advance(61 * time.Minute)
		f.tab.set(func(tab *fakeTab) { tab.shortClear = true })
		f.sweep()
		// A removal of ours started; the box then holds text that is no prefix of
		// the item's text.
		f.tab.set(func(tab *fakeTab) { tab.shortClear = false; tab.box = "hello" })
		f.sweep()
		gomega.Expect(f.tab.draft()).To(gomega.Equal("hello"))
		gomega.Expect(f.item(item.ID).ClearedAt).To(gomega.BeNil())
	})

	ginkgo.It("does not mark the text cleared when the removal failed", func() {
		f.tab.set(func(tab *fakeTab) {
			tab.afterText = func(tab *fakeTab) { tab.notLive = true }
		})
		item := f.enqueue("/compact")
		f.advance(61 * time.Minute)
		f.tab.set(func(tab *fakeTab) { tab.typeError = stderrors.New("terminal gone") })
		f.sweep()
		gomega.Expect(f.item(item.ID).ClearedAt).To(gomega.BeNil())
		gomega.Expect(f.tab.draft()).To(gomega.Equal("/compact"))
		f.tab.set(func(tab *fakeTab) { tab.typeError = nil })
		f.sweep()
		gomega.Expect(f.tab.draft()).To(gomega.BeEmpty())
		gomega.Expect(f.item(item.ID).ClearedAt).NotTo(gomega.BeNil())
	})

	ginkgo.It("leaves a draft that is not the item's text in the input line", func() {
		f.tab.set(func(tab *fakeTab) {
			tab.afterText = func(tab *fakeTab) { tab.notLive = true }
		})
		item := f.enqueue("/compact")
		f.tab.set(func(tab *fakeTab) { tab.box = "/compact and more" })
		f.advance(61 * time.Minute)
		f.sweep()
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(UnprovenInboxItemState))
		gomega.Expect(f.tab.draft()).To(gomega.Equal("/compact and more"))
		gomega.Expect(f.item(item.ID).ClearedAt).NotTo(gomega.BeNil())
	})

	ginkgo.DescribeTable("ends unproven when the transcript never shows the message",
		func(broken func(tab *fakeTab), keys []string, reason string) {
			f.tab.set(broken)
			item := f.enqueue("hello")
			unproven := f.item(item.ID)
			gomega.Expect(unproven.State).To(gomega.Equal(UnprovenInboxItemState))
			gomega.Expect(unproven.Reason).To(gomega.ContainSubstring(reason))
			gomega.Expect(unproven.DeliveredAt).To(gomega.BeNil())
			gomega.Expect(unproven.ClosedAt).NotTo(gomega.BeNil())
			gomega.Expect(f.tab.pressed()).To(gomega.Equal(keys))

			f.sweep()
			f.restart()
			f.sweep()
			gomega.Expect(f.tab.pressed()).To(gomega.Equal(keys), "an unproven item is never sent again")
		},
		ginkgo.Entry("the box became empty and nothing was recorded",
			func(tab *fakeTab) { tab.recordsAs = func(string) []string { return nil } },
			[]string{"hello", enterKey}, "Enter"),
		ginkgo.Entry("a similar text was recorded",
			func(tab *fakeTab) {
				tab.recordsAs = func(text string) []string { return []string{userEntry(text + " there")} }
			},
			[]string{"hello", enterKey}, "Enter"),
		ginkgo.Entry("a similar text was queued",
			func(tab *fakeTab) {
				tab.recordsAs = func(text string) []string { return []string{enqueueEntry("Hello")} }
			},
			[]string{"hello", enterKey}, "Enter"),
		ginkgo.Entry("Enter had no effect",
			func(tab *fakeTab) { tab.swallowsEnter = true },
			[]string{"hello", enterKey, enterKey, enterKey}, "Enter"),
		ginkgo.Entry("the text never showed in the box",
			func(tab *fakeTab) { tab.losesText = true },
			[]string{"hello"}, "never showed"),
	)

	ginkgo.It("types a long message of several lines in pieces and submits it as one", func() {
		text := "first line\n\n  indented " + strings.Repeat("ä", 400) + "\nlast"
		item := f.enqueue(text)
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.recorded(text)).To(gomega.Equal(1))
		keys := f.tab.pressed()
		gomega.Expect(strings.Join(keys[:len(keys)-1], "")).To(gomega.Equal(text))
		gomega.Expect(keys[len(keys)-1]).To(gomega.Equal(enterKey))
		for _, key := range keys {
			gomega.Expect(len([]rune(key))).To(gomega.BeNumerically("<=", tabPieceRunes))
			gomega.Expect(key == "\n" || !strings.Contains(key, "\n")).To(gomega.BeTrue(), "a line break is its own key")
		}
	})

	ginkgo.It("presses Enter again when one was swallowed, and submits the message once", func() {
		swallowed := false
		f.tab.set(func(tab *fakeTab) { tab.swallowsEnter = true })
		f.tab.set(func(tab *fakeTab) {
			tab.afterEnter = func(tab *fakeTab) { swallowed, tab.swallowsEnter = true, false }
		})
		item := f.enqueue("hello")
		gomega.Expect(swallowed).To(gomega.BeTrue())
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"hello", enterKey, enterKey}))
		gomega.Expect(f.recorded("hello")).To(gomega.Equal(1))
	})

	ginkgo.It("does not press Enter again when a person added to the swallowed text", func() {
		f.tab.set(func(tab *fakeTab) {
			tab.swallowsEnter = true
			tab.afterEnter = func(tab *fakeTab) { tab.box += " and mine" }
		})
		item := f.enqueue("hello")
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(UnprovenInboxItemState))
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"hello", enterKey}))
		gomega.Expect(f.tab.draft()).To(gomega.Equal("hello and mine"))
	})

	ginkgo.It("submits a message that is a numbered list", func() {
		item := f.enqueue("1. Rebase the branch\n2. Run the tests")
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))
	})

	ginkgo.It("holds a message back while an identical one is still queued", func() {
		f.tab.set(func(tab *fakeTab) { tab.busy = true })
		first := f.enqueue("continue")
		f.tab.set(func(tab *fakeTab) { tab.swallowsEnter = true })
		second := f.enqueue("continue")
		gomega.Expect(f.item(first.ID).State).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.item(second.ID).State).To(gomega.Equal(AcceptedInboxItemState))
		gomega.Expect(f.item(second.ID).Reason).To(gomega.Equal(tabReasonTwin))

		appendEntries(f.tab.transcript, dequeueEntry, userEntry("continue"))
		f.sweep()
		gomega.Expect(f.item(second.ID).State).NotTo(gomega.Equal(DeliveredInboxItemState),
			"the first one's turn is no proof of the second")
		gomega.Expect(f.tab.draft()).To(gomega.Equal("continue"))
	})

	ginkgo.It("does not send a message again whose text vanished before the transcript is written", func() {
		f.inbox.timing.Proof = time.Millisecond
		f.tab.set(func(tab *fakeTab) {
			tab.afterText = func(tab *fakeTab) { tab.menu = true }
		})
		item := f.enqueue("hello")
		f.tab.set(func(tab *fakeTab) { tab.menu, tab.box = false, "" })
		f.sweep()
		gomega.Expect(f.item(item.ID).Reason).To(gomega.Equal(tabReasonMaybeSent))
		appendEntries(f.tab.transcript, userEntry("hello"))
		f.sweep()
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"hello"}))
	})

	ginkgo.It("does not send a message again that a person submitted during a long turn", func() {
		busy := RegistryEntry{PID: 1, SessionID: tabSessionID, Entrypoint: "cli", Status: "busy"}
		f.registry.set(nil, busy)
		f.tab.set(func(tab *fakeTab) {
			tab.afterText = func(tab *fakeTab) {
				tab.box = ""
				appendEntries(tab.transcript, textlessEnqueueEntry)
			}
		})
		item := f.enqueue("hello")
		gomega.Expect(f.item(item.ID).Reason).To(gomega.Equal(tabReasonMaybeSent))
		f.advance(4 * time.Minute)
		f.sweep()
		f.registry.set(stderrors.New("unreadable"))
		f.sweep()
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"hello"}))

		f.registry.set(nil, busy)
		appendEntries(f.tab.transcript, dequeueEntry, userEntry("hello"))
		f.sweep()
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"hello"}))
	})

	ginkgo.It("does not press Enter on a message the person took back from the queue", func() {
		f.registry.set(nil, RegistryEntry{PID: 1, SessionID: tabSessionID, Entrypoint: "cli", Status: "busy"})
		f.tab.set(func(tab *fakeTab) { tab.recordsAs = func(string) []string { return []string{textlessEnqueueEntry} } })
		item := f.enqueue("hello")
		gomega.Expect(f.item(item.ID).Reason).To(gomega.Equal(tabReasonMaybeQueued))
		f.advance(4 * time.Minute)
		f.tab.set(func(tab *fakeTab) { tab.box = "hello" })
		f.sweep()
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(UnprovenInboxItemState))
		gomega.Expect(f.item(item.ID).Reason).To(gomega.Equal(tabReasonStillInBox))
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"hello", enterKey}))
	})

	ginkgo.It("finishes the text when the status is unreadable for a moment", func() {
		f.inbox.timing.Poll, f.inbox.timing.Draw = time.Millisecond, 10*time.Second
		f.tab.set(func(tab *fakeTab) {
			tab.afterText = func(tab *fakeTab) {
				tab.afterText = nil
				f.registry.failNext(3)
			}
		})
		item := f.enqueue("first line\nsecond line")
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.recorded("first line\nsecond line")).To(gomega.Equal(1))
	})

	ginkgo.It("says so when the status stays unreadable between two pieces", func() {
		f.tab.set(func(tab *fakeTab) {
			tab.afterText = func(*fakeTab) { f.registry.set(stderrors.New("unreadable")) }
		})
		item := f.enqueue("first line\nsecond line")
		gomega.Expect(f.saved()[0].Reason).To(gomega.Equal(tabReasonStatusTyping))
		gomega.Expect(f.saved()[0].ID).To(gomega.Equal(item.ID))
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"first line"}))
	})

	ginkgo.It("stops typing when a prompt opens between two pieces", func() {
		f.tab.set(func(tab *fakeTab) {
			tab.afterText = func(tab *fakeTab) {
				tab.menu = true
				f.registry.set(nil, RegistryEntry{PID: 1, SessionID: tabSessionID, Entrypoint: "cli", Status: "waiting"})
			}
		})
		item := f.enqueue("options\n1\n2")
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"options"}))
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(AcceptedInboxItemState))
	})

	ginkgo.It("waits for the end of the turn when a queued message is not recorded", func() {
		f.registry.set(nil, RegistryEntry{PID: 1, SessionID: tabSessionID, Entrypoint: "cli", Status: "busy"})
		f.tab.set(func(tab *fakeTab) {
			tab.recordsAs = func(string) []string { return []string{textlessEnqueueEntry} }
		})
		item := f.enqueue("hello")
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(AcceptedInboxItemState))
		appendEntries(f.tab.transcript, dequeueEntry, userEntry("hello"))
		f.sweep()
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"hello", enterKey}))
	})

	ginkgo.It("holds a slash command until the turn is over, but not a message", func() {
		status := func(status string) {
			f.registry.set(nil, RegistryEntry{PID: 1, SessionID: tabSessionID, Entrypoint: "cli", Status: status})
		}
		status("busy")
		message := f.enqueue("hello")
		command := f.enqueue("/compact")
		gomega.Expect(f.item(message.ID).State).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.item(command.ID).State).To(gomega.Equal(AcceptedInboxItemState))
		gomega.Expect(f.item(command.ID).Reason).To(gomega.Equal(tabReasonTurn))
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"hello", enterKey}))
		status("shell")
		f.sweep()
		gomega.Expect(f.item(command.ID).State).To(gomega.Equal(DeliveredInboxItemState))
	})

	ginkgo.It("does not take an older identical message for this one", func() {
		appendEntries(f.tab.transcript, userEntry("hello"))
		f.tab.set(func(tab *fakeTab) { tab.recordsAs = func(string) []string { return nil } })
		item := f.enqueue("hello")
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(UnprovenInboxItemState))
	})

	ginkgo.It("submits two simultaneous messages separately and in the accepted order", func() {
		var posts sync.WaitGroup
		for _, text := range []string{"first", "second"} {
			posts.Go(func() {
				defer ginkgo.GinkgoRecover()
				_, _, err := f.inbox.Enqueue(context.Background(), tabSessionID, InboxRequest{Text: text})
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
			})
		}
		posts.Wait()
		f.inbox.background.Wait()
		f.sweep()

		items := f.items(tabSessionID)
		gomega.Expect(items).To(gomega.HaveLen(2))
		gomega.Expect(f.tab.pressed()).To(gomega.Equal(
			[]string{items[0].Text, enterKey, items[1].Text, enterKey}))
		gomega.Expect(f.recorded("first")).To(gomega.Equal(1))
		gomega.Expect(f.recorded("second")).To(gomega.Equal(1))
	})

	ginkgo.It("finishes one session while another one is held", func() {
		gate := make(chan struct{})
		f.tab.set(func(tab *fakeTab) { tab.gate = gate })
		ctx := context.Background()
		_, _, err := f.inbox.Enqueue(ctx, tabSessionID, InboxRequest{Text: "held"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		_, _, err = f.inbox.Enqueue(ctx, otherTabSessionID, InboxRequest{Text: "free"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		f.inbox.Sweep(ctx)

		gomega.Eventually(func() InboxItemState { return f.items(otherTabSessionID)[0].State }).
			Should(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.items(tabSessionID)[0].State).To(gomega.Equal(AcceptedInboxItemState))

		close(gate)
		f.inbox.background.Wait()
		gomega.Expect(f.items(tabSessionID)[0].State).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"held", enterKey}))
	})

	ginkgo.It("waits while another writer holds the session's lock", func() {
		release, ok := f.locks.TryAcquire(tabSessionID)
		gomega.Expect(ok).To(gomega.BeTrue())
		item := f.enqueue("hello")
		f.sweep()
		gomega.Expect(f.tab.pressed()).To(gomega.BeEmpty())
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(AcceptedInboxItemState))
		release()
		f.sweep()
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))
	})

	ginkgo.It("holds the session's lock while it delivers and gives it back", func() {
		held := false
		f.tab.set(func(tab *fakeTab) {
			tab.afterText = func(*fakeTab) {
				_, free := f.locks.TryAcquire(tabSessionID)
				held = !free
			}
		})
		f.enqueue("hello")
		gomega.Expect(held).To(gomega.BeTrue())
		release, ok := f.locks.TryAcquire(tabSessionID)
		gomega.Expect(ok).To(gomega.BeTrue())
		release()
	})

	ginkgo.DescribeTable("sends no key while the box is not free, and delivers once it is",
		func(blocked func(tab *fakeTab), cleared func(tab *fakeTab)) {
			f.tab.set(blocked)
			before := f.tab.draft()
			first := f.enqueue("first")
			second := f.enqueue("second")
			f.sweep()
			f.sweep()
			gomega.Expect(f.tab.pressed()).To(gomega.BeEmpty())
			gomega.Expect(f.tab.draft()).To(gomega.Equal(before))
			gomega.Expect(f.item(first.ID).State).To(gomega.Equal(AcceptedInboxItemState))
			gomega.Expect(f.item(first.ID).Reason).NotTo(gomega.BeEmpty())
			gomega.Expect(f.item(first.ID).Reason).NotTo(gomega.ContainSubstring("private"))

			f.tab.set(cleared)
			f.sweep()
			gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"first", enterKey, "second", enterKey}))
			gomega.Expect(f.item(first.ID).State).To(gomega.Equal(DeliveredInboxItemState))
			gomega.Expect(f.item(second.ID).State).To(gomega.Equal(DeliveredInboxItemState))
		},
		ginkgo.Entry("a person's draft",
			func(tab *fakeTab) { tab.box = "a private draft" }, func(tab *fakeTab) { tab.box = "" }),
		ginkgo.Entry("a draft equal to the message",
			func(tab *fakeTab) { tab.box = "first" }, func(tab *fakeTab) { tab.box = "" }),
		ginkgo.Entry("an open menu",
			func(tab *fakeTab) { tab.menu = true }, func(tab *fakeTab) { tab.menu = false }),
	)

	ginkgo.It("does not press Enter when a draft appears after typing, and deletes nothing", func() {
		f.tab.set(func(tab *fakeTab) {
			tab.afterText = func(tab *fakeTab) { tab.box += " and mine" }
		})
		item := f.enqueue("hello")
		f.sweep()
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"hello"}))
		gomega.Expect(f.tab.draft()).To(gomega.Equal("hello and mine"))
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(UnprovenInboxItemState))
	})

	ginkgo.It("counts the message as delivered when the person pressed Enter themselves", func() {
		f.tab.set(func(tab *fakeTab) {
			tab.afterText = func(tab *fakeTab) {
				tab.box = ""
				appendEntries(tab.transcript, userEntry("hello"))
			}
		})
		item := f.enqueue("hello")
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"hello"}))
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))
	})

	ginkgo.It("waits when a menu opens after typing, and submits once it is closed", func() {
		f.tab.set(func(tab *fakeTab) { tab.afterText = func(tab *fakeTab) { tab.menu = true } })
		item := f.enqueue("hello")
		f.sweep()
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"hello"}))
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(AcceptedInboxItemState))
		f.tab.set(func(tab *fakeTab) { tab.menu = false })
		f.sweep()
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"hello", enterKey}))
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))
	})

	ginkgo.It("does not type when the state before typing cannot be saved", func() {
		f.store.set(func(items []InboxItem) bool { return items[0].WriteStartedAt != nil })
		item := f.enqueue("hello")
		f.sweep()
		gomega.Expect(f.tab.pressed()).To(gomega.BeEmpty())
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(AcceptedInboxItemState))
		f.store.set(nil)
		f.sweep()
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"hello", enterKey}))
	})

	ginkgo.It("does not press Enter when the state before Enter cannot be saved", func() {
		f.store.set(func(items []InboxItem) bool { return items[0].SubmittedAt != nil })
		item := f.enqueue("hello")
		f.sweep()
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"hello"}))
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(AcceptedInboxItemState))
		f.store.set(nil)
		f.sweep()
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"hello", enterKey}))
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))
	})

	ginkgo.It("does not send a message again when only its proof could not be saved", func() {
		f.store.set(func(items []InboxItem) bool { return items[0].State == DeliveredInboxItemState })
		item := f.enqueue("hello")
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(AcceptedInboxItemState))
		f.store.set(nil)
		f.sweep()
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.recorded("hello")).To(gomega.Equal(1))
	})

	ginkgo.It("keeps an item whose typing failed, and says why", func() {
		f.tab.set(func(tab *fakeTab) { tab.typeError = stderrors.New("socket gone") })
		item := f.enqueue("hello")
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(AcceptedInboxItemState))
		gomega.Expect(f.item(item.ID).Reason).To(gomega.ContainSubstring("socket gone"))
		f.tab.set(func(tab *fakeTab) { tab.typeError = nil })
		f.sweep()
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.item(item.ID).Reason).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("TabInbox after a restart", func() {
	var f *tabFixture

	ginkgo.BeforeEach(func() {
		f = newTabFixture()
	})

	// One entry per row of the table in docs/inbox.md § After a restart, plus the
	// transcript search that comes before every row.
	ginkgo.DescribeTable("continues from what was saved",
		func(typed bool, submitted bool, box string, received bool, keys []string, state InboxItemState) {
			now := f.clock.Now()
			appendEntries(f.tab.transcript, userEntry("hello"))
			offset, err := NewTabTranscripts(f.projects).Size(context.Background(), tabSessionID)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			item := InboxItem{
				ID: "item", Kind: MessageInboxItemKind, Text: "hello", State: AcceptedInboxItemState,
				AcceptedAt: now, ExpiresAt: now.Add(libtime.Duration(time.Hour)),
			}
			if typed {
				item.WriteStartedAt, item.TranscriptOffset = now.Ptr(), &offset
			}
			if submitted {
				item.SubmittedAt = now.Ptr()
			}
			if received {
				appendEntries(f.tab.transcript, userEntry("hello"))
			}
			gomega.Expect(f.store.Save(context.Background(), tabSessionID, []InboxItem{item})).To(gomega.Succeed())
			f.tab.set(func(tab *fakeTab) { tab.box = box })

			f.restart()
			if submitted {
				f.inbox.timing.Proof = time.Minute
			}
			f.sweep()

			gomega.Expect(f.tab.pressed()).To(gomega.Equal(keys))
			settled := f.item("item")
			gomega.Expect(settled.State).To(gomega.Equal(state))
			gomega.Expect(f.saved()).To(gomega.Equal([]InboxItem{settled}))
			f.sweep()
			gomega.Expect(f.tab.pressed()).To(gomega.Equal(keys))
			// One "hello" was there before this delivery.
			gomega.Expect(f.recorded("hello")).To(gomega.BeNumerically("<=", 2), "submitted twice")
		},
		ginkgo.Entry("nothing written, box empty",
			false, false, "", false, []string{"hello", enterKey}, DeliveredInboxItemState),
		ginkgo.Entry("nothing written, box not empty",
			false, false, "a draft", false, nil, AcceptedInboxItemState),
		ginkgo.Entry("typing started, box empty",
			true, false, "", false, []string{"hello", enterKey}, DeliveredInboxItemState),
		ginkgo.Entry("typing started, box holds the text",
			true, false, "hello", false, []string{enterKey}, DeliveredInboxItemState),
		ginkgo.Entry("typing started, box holds part of the text",
			true, false, "hel", false, nil, UnprovenInboxItemState),
		ginkgo.Entry("typing started, box holds more than the text",
			true, false, "hello you", false, nil, UnprovenInboxItemState),
		ginkgo.Entry("submitted, box holds the text",
			true, true, "hello", false, []string{enterKey}, DeliveredInboxItemState),
		ginkgo.Entry("submitted, box empty",
			true, true, "", false, nil, UnprovenInboxItemState),
		ginkgo.Entry("submitted, box holds something else",
			true, true, "a draft", false, nil, UnprovenInboxItemState),
		ginkgo.Entry("typing started, message in the transcript, box empty",
			true, false, "", true, nil, DeliveredInboxItemState),
		ginkgo.Entry("typing started, message in the transcript, same text in the box",
			true, false, "hello", true, nil, DeliveredInboxItemState),
		ginkgo.Entry("submitted, message in the transcript, box empty",
			true, true, "", true, nil, DeliveredInboxItemState),
		ginkgo.Entry("submitted, message in the transcript, same text in the box",
			true, true, "hello", true, nil, DeliveredInboxItemState),
	)

	ginkgo.It("does not hold up the queue forever when the transcript cannot be searched", func() {
		now := f.clock.Now()
		offset := int64(1000)
		gomega.Expect(f.store.Save(context.Background(), tabSessionID, []InboxItem{{
			ID: "item", Text: "hello", State: AcceptedInboxItemState, TranscriptOffset: &offset,
			ExpiresAt: now.Add(libtime.Duration(time.Hour)), WriteStartedAt: now.Ptr(),
		}})).To(gomega.Succeed())
		f.restart()
		f.sweep()
		gomega.Expect(f.item("item").State).To(gomega.Equal(AcceptedInboxItemState))
		gomega.Expect(f.item("item").Reason).To(gomega.ContainSubstring("transcript"))
		f.advance(61 * time.Minute)
		f.sweep()
		gomega.Expect(f.item("item").State).To(gomega.Equal(UnprovenInboxItemState))
		gomega.Expect(f.tab.pressed()).To(gomega.BeEmpty())
	})

	ginkgo.It("does not guess when a typed item does not say where to look", func() {
		now := f.clock.Now()
		appendEntries(f.tab.transcript, userEntry("hello"))
		gomega.Expect(f.store.Save(context.Background(), tabSessionID, []InboxItem{{
			ID: "item", Text: "hello", State: AcceptedInboxItemState,
			ExpiresAt: now.Add(libtime.Duration(time.Hour)), WriteStartedAt: now.Ptr(),
		}})).To(gomega.Succeed())
		f.restart()
		f.sweep()
		gomega.Expect(f.item("item").State).To(gomega.Equal(UnprovenInboxItemState))
		gomega.Expect(f.tab.pressed()).To(gomega.BeEmpty())
	})

	ginkgo.It("does not guess when a submitted item does not say that it was typed", func() {
		now := f.clock.Now()
		appendEntries(f.tab.transcript, userEntry("hello"))
		gomega.Expect(f.store.Save(context.Background(), tabSessionID, []InboxItem{{
			ID: "item", Text: "hello", State: AcceptedInboxItemState,
			ExpiresAt: now.Add(libtime.Duration(time.Hour)), SubmittedAt: now.Ptr(),
		}})).To(gomega.Succeed())
		f.restart()
		f.sweep()
		gomega.Expect(f.item("item").State).To(gomega.Equal(UnprovenInboxItemState))
		gomega.Expect(f.tab.pressed()).To(gomega.BeEmpty())
	})

	ginkgo.It("decides nothing when the daemon stops during a delivery", func() {
		f.tab.set(func(tab *fakeTab) {
			tab.recordsAs = func(string) []string {
				f.cancel()
				return nil
			}
		})
		item := f.enqueue("hello")
		gomega.Expect(f.saved()[0].State).To(gomega.Equal(AcceptedInboxItemState))
		gomega.Expect(f.saved()[0].SubmittedAt).NotTo(gomega.BeNil())
		appendEntries(f.tab.transcript, userEntry("hello"))
		f.restart()
		f.sweep()
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"hello", enterKey}))
	})

	ginkgo.It("ends unproven, not expired, when the deadline passes after typing", func() {
		f.tab.set(func(tab *fakeTab) { tab.afterText = func(tab *fakeTab) { tab.menu = true } })
		item := f.enqueue("hello")
		f.advance(61 * time.Minute)
		f.tab.set(func(tab *fakeTab) { tab.menu = false })
		f.sweep()
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(UnprovenInboxItemState))
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{
			"hello", strings.Repeat(backspaceKey, len("hello")),
		}))
		gomega.Expect(f.tab.draft()).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("TabInbox after the delivery", func() {
	var f *tabFixture

	ginkgo.BeforeEach(func() {
		f = newTabFixture()
	})

	ginkgo.It("reads ran once the turn containing the message ended", func() {
		item := f.enqueue("hello")
		f.sweep()
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))
		appendEntries(f.tab.transcript, turnEndEntry)
		f.restart()
		f.sweep()
		ran := f.item(item.ID)
		gomega.Expect(ran.State).To(gomega.Equal(RanInboxItemState))
		gomega.Expect(ran.ClosedAt.Time()).To(gomega.BeTemporally("==",
			time.Date(2026, 12, 29, 10, 5, 0, 0, time.UTC)))
	})

	ginkgo.It("does not take the end of the turn before a queued message for its own", func() {
		f.tab.set(func(tab *fakeTab) { tab.busy = true })
		item := f.enqueue("hello")
		appendEntries(f.tab.transcript, turnEndEntry)
		f.sweep()
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))
		appendEntries(f.tab.transcript, dequeueEntry, userEntry("hello"), turnEndEntry)
		f.sweep()
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(RanInboxItemState))
	})

	ginkgo.It("says when a queued message was pulled back, and does not send it again", func() {
		f.tab.set(func(tab *fakeTab) { tab.busy = true })
		item := f.enqueue("hello")
		appendEntries(f.tab.transcript, popAllEntry, turnEndEntry)
		f.sweep()
		f.sweep()
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))
		gomega.Expect(f.item(item.ID).Reason).To(gomega.ContainSubstring("taken back"))
		gomega.Expect(f.tab.pressed()).To(gomega.Equal([]string{"hello", enterKey}))
	})

	ginkgo.It("ends the items of a session that stays gone, and keeps them through a resume", func() {
		delivered := f.enqueue("hello")
		f.tab.set(func(tab *fakeTab) { tab.box = "a draft" })
		waiting := f.enqueue("waiting")

		f.registry.set(nil)
		f.sweep()
		f.advance(4 * time.Minute)
		f.sweep()
		f.registry.set(nil, RegistryEntry{PID: 9, SessionID: tabSessionID, Entrypoint: "cli"})
		f.sweep()
		gomega.Expect(f.item(waiting.ID).State).To(gomega.Equal(AcceptedInboxItemState))

		f.registry.set(nil)
		f.sweep()
		f.registry.set(stderrors.New("unreadable"))
		f.advance(6 * time.Minute)
		f.sweep()
		gomega.Expect(f.saved()[1].State).To(gomega.Equal(AcceptedInboxItemState), "an unreadable registry proves nothing")
		f.registry.set(nil)
		f.sweep()

		saved := f.saved()
		gomega.Expect(saved[0].ID).To(gomega.Equal(delivered.ID))
		gomega.Expect(saved[0].State).To(gomega.Equal(SessionEndedInboxItemState))
		gomega.Expect(saved[0].Reason).To(gomega.Equal(inboxReasonCloseUnobserved))
		gomega.Expect(saved[1].State).To(gomega.Equal(SessionEndedInboxItemState))
		gomega.Expect(saved[1].Reason).To(gomega.BeEmpty())
		gomega.Expect(f.items(tabSessionID)).To(gomega.Equal(saved), "a caller can still read what became of them")
	})

	ginkgo.It("does not deliver a proven answer again after the tab was gone and resumed", func() {
		request := InboxRequest{Text: "yes", AnswerID: "a1"}
		first, _, err := f.post(request)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		f.registry.set(nil)
		f.sweep()
		f.advance(6 * time.Minute)
		f.sweep()
		gomega.Expect(f.saved()[0].State).To(gomega.Equal(SessionEndedInboxItemState))
		f.registry.set(nil, RegistryEntry{PID: 9, SessionID: tabSessionID, Entrypoint: "cli", Status: "idle"})
		again, deduplicated, err := f.post(request)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(deduplicated).To(gomega.BeTrue())
		gomega.Expect(again.ID).To(gomega.Equal(first.ID))
		gomega.Expect(f.recorded("yes")).To(gomega.Equal(1))
	})

	ginkgo.It("starts no delivery once the daemon is stopping", func() {
		f.inbox.Drain(time.Second)
		item := f.enqueue("hello")
		f.sweep()
		gomega.Expect(f.tab.pressed()).To(gomega.BeEmpty())
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(AcceptedInboxItemState))

		f.restart()
		f.sweep()
		gomega.Expect(f.item(item.ID).State).To(gomega.Equal(DeliveredInboxItemState))
	})

	ginkgo.It("can be stopped while messages arrive", func() {
		var senders sync.WaitGroup
		for index := range 20 {
			senders.Add(1)
			go func() {
				defer senders.Done()
				_, _, _ = f.inbox.Enqueue(context.Background(), tabSessionID, InboxRequest{Text: fmt.Sprintf("message %d", index)})
				f.inbox.Sweep(context.Background())
			}()
		}
		f.inbox.Drain(10 * time.Second)
		senders.Wait()
	})

	ginkgo.It("removes a session's file seven days after its last item settled", func() {
		f.enqueue("hello")
		appendEntries(f.tab.transcript, turnEndEntry)
		f.sweep()
		f.advance(6 * 24 * time.Hour)
		f.sweep()
		gomega.Expect(f.saved()).To(gomega.HaveLen(1))
		f.advance(25 * time.Hour)
		f.sweep()
		gomega.Expect(f.store.Sessions(context.Background())).To(gomega.BeEmpty())
		gomega.Expect(f.items(tabSessionID)).To(gomega.BeEmpty())
		f.enqueue("again")
		gomega.Expect(f.saved()).To(gomega.HaveLen(1))
	})
})
