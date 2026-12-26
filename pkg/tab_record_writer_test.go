// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	stderrors "errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// recordingRecordWriter records every record and the token it arrived with.
type recordingRecordWriter struct {
	mutex sync.Mutex
	posts []recordedPost
	seen  chan struct{}
}

// recordedPost is one post and its token.
type recordedPost struct {
	token  string
	record ObservedRecord
}

func (w *recordingRecordWriter) Post(_ context.Context, token string, record ObservedRecord) error {
	w.mutex.Lock()
	w.posts = append(w.posts, recordedPost{token: token, record: record})
	w.mutex.Unlock()
	select {
	case w.seen <- struct{}{}:
	default:
	}
	return nil
}

func (w *recordingRecordWriter) snapshot() []recordedPost {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	out := make([]recordedPost, len(w.posts))
	copy(out, w.posts)
	return out
}

// fakeTabLedgerLookup answers Lookup from a map.
type fakeTabLedgerLookup struct {
	rows map[string]*LedgerRow
	err  error
}

func (f *fakeTabLedgerLookup) Lookup(_ context.Context, id string) (*LedgerRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.rows[id], nil
}

// flakyTabLedgerLookup fails the first lookup, then answers the row — the
// store-outage shape the writer must retry rather than freeze at empty.
type flakyTabLedgerLookup struct {
	mutex sync.Mutex
	calls int
	row   *LedgerRow
}

func (f *flakyTabLedgerLookup) Lookup(_ context.Context, _ string) (*LedgerRow, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.calls++
	if f.calls == 1 {
		return nil, fmt.Errorf("store down")
	}
	return f.row, nil
}

// nilUntilTabLedgerLookup answers 404 (nil row) for the first `until` lookups,
// then the row — the shape of a spawn whose ledger write lands after the tab
// registers in the registry.
type nilUntilTabLedgerLookup struct {
	mutex sync.Mutex
	calls int
	until int
	row   *LedgerRow
}

func (f *nilUntilTabLedgerLookup) Lookup(_ context.Context, _ string) (*LedgerRow, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.calls++
	if f.calls <= f.until {
		return nil, nil
	}
	return f.row, nil
}

func (f *nilUntilTabLedgerLookup) count() int {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return f.calls
}

// errUntilTabLedgerLookup answers with an error for the first `until` calls,
// then the row: a ledger store outage, distinct from a 404.
type errUntilTabLedgerLookup struct {
	mutex sync.Mutex
	calls int
	until int
	row   *LedgerRow
}

func (f *errUntilTabLedgerLookup) Lookup(_ context.Context, _ string) (*LedgerRow, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.calls++
	if f.calls <= f.until {
		return nil, stderrors.New("ledger store unreachable")
	}
	return f.row, nil
}

var _ = ginkgo.Describe("TabRecordWriter", func() {
	ginkgo.It("posts the role from the spawn ledger", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "busy", Entrypoint: "cli",
		})
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"busy","at":"2026-12-13T09:41:11.123456Z"}`)

		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), nil, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			heartbeatDir, attentionDir,
			WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, time.Hour),
			WithTabRecordLedger(&fakeTabLedgerLookup{rows: map[string]*LedgerRow{
				"tab-1": {SessionID: "tab-1", Role: "human"},
			}}),
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- tabWriter.Run(ctx) }()

		gomega.Eventually(func() string {
			posts := writer.snapshot()
			if len(posts) == 0 {
				return ""
			}
			return posts[0].record.Role
		}, time.Second, 5*time.Millisecond).Should(gomega.Equal("worker"))

		cancel()
		gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
	})

	ginkgo.It("retries a failed ledger role lookup on the next refresh", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "busy", Entrypoint: "cli",
		})
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"busy","at":"2026-12-13T09:41:11.123456Z"}`)

		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), nil, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			heartbeatDir, attentionDir,
			WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, 5*time.Millisecond),
			WithTabRecordLedger(&flakyTabLedgerLookup{row: &LedgerRow{SessionID: "tab-1", Role: "manager"}}),
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- tabWriter.Run(ctx) }()

		gomega.Eventually(func() bool {
			for _, post := range writer.snapshot() {
				if post.record.Role == "manager" {
					return true
				}
			}
			return false
		}, time.Second, 5*time.Millisecond).Should(gomega.BeTrue())

		cancel()
		gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
	})

	ginkgo.It("retries a 404 until the spawn's ledger row appears", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "busy", Entrypoint: "cli",
		})
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"busy","at":"2026-12-13T09:41:11.123456Z"}`)

		lookup := &nilUntilTabLedgerLookup{until: 2, row: &LedgerRow{SessionID: "tab-1", Role: "human"}}
		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), nil, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			heartbeatDir, attentionDir,
			WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, 5*time.Millisecond),
			WithTabRecordLedger(lookup),
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- tabWriter.Run(ctx) }()

		gomega.Eventually(func() bool {
			for _, post := range writer.snapshot() {
				if post.record.Role == "worker" {
					return true
				}
			}
			return false
		}, time.Second, 5*time.Millisecond).Should(gomega.BeTrue())

		cancel()
		gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
	})

	ginkgo.It("posts no role-less record while the spawn's ledger row is in flight", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "busy", Entrypoint: "cli",
		})
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"busy","at":"2026-12-13T09:41:11.123456Z"}`)

		// One 404 defers the first post; the next poll tick finds the row.
		lookup := &nilUntilTabLedgerLookup{until: 1, row: &LedgerRow{SessionID: "tab-1", Role: "human"}}
		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), nil, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			heartbeatDir, attentionDir,
			WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, 5*time.Millisecond),
			WithTabRecordLedger(lookup),
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- tabWriter.Run(ctx) }()

		gomega.Eventually(func() bool {
			for _, post := range writer.snapshot() {
				if post.record.Role == "worker" {
					return true
				}
			}
			return false
		}, time.Second, 5*time.Millisecond).Should(gomega.BeTrue())
		// No record may carry the unresolved (empty) role: the comparison would
		// count ledger.role for every pass in the gap between the first post and
		// the spawn's ledger row arriving.
		for _, post := range writer.snapshot() {
			gomega.Expect(post.record.Role).To(gomega.Equal("worker"))
		}

		cancel()
		gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
	})

	ginkgo.It("resolves the role through the poll tick after a failed lookup", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "busy", Entrypoint: "cli",
		})
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"busy","at":"2026-12-13T09:41:11.123456Z"}`)

		lookup := &errUntilTabLedgerLookup{
			until: tabRolePollRetries - 2,
			row:   &LedgerRow{SessionID: "tab-1", Role: "human"},
		}
		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		// The repost tick is an hour away: after a failed lookup posts the
		// record with the unresolved role, only the poll tick can re-enter
		// refresh, so the role resolves at the poll cadence, not in 30 s.
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), nil, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			heartbeatDir, attentionDir,
			WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, time.Hour),
			WithTabRecordLedger(lookup),
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- tabWriter.Run(ctx) }()

		// A failed lookup posts the record at once and the poll keeps retrying
		// (bounded by tabRolePollRetries): the role resolves when the store
		// answers, not freeze empty.
		gomega.Eventually(func() bool {
			for _, post := range writer.snapshot() {
				if post.record.Role == "worker" {
					return true
				}
			}
			return false
		}, 2*time.Second, 5*time.Millisecond).Should(gomega.BeTrue())

		cancel()
		gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
	})

	ginkgo.It("posts the exited record while the ledger role is unresolved", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "busy", Entrypoint: "cli",
		})
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"busy","at":"2026-12-13T09:41:11.123456Z"}`)

		lookup := &nilUntilTabLedgerLookup{until: 1000000}
		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), nil, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			heartbeatDir, attentionDir,
			WithTabRecordIntervals(20*time.Millisecond, 10*time.Millisecond, time.Hour),
			WithTabRecordLedger(lookup),
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { tabWriter.Run(ctx); done <- nil }()

		gomega.Eventually(lookup.count, time.Second, 5*time.Millisecond).
			Should(gomega.BeNumerically(">=", 1))

		// SessionEnd removes the activity file; the exited record must post
		// even though the role is still unresolved.
		gomega.Expect(os.Remove(filepath.Join(heartbeatDir, "tab-1.json"))).To(gomega.Succeed())
		gomega.Eventually(func() bool {
			for _, post := range writer.snapshot() {
				if post.record.Activity == ObservedActivityExited {
					return true
				}
			}
			return false
		}, time.Second, 5*time.Millisecond).Should(gomega.BeTrue())

		cancel()
		gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
	})

	ginkgo.It("retries the ledger lookup on the poll tick, not the repost tick", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "busy", Entrypoint: "cli",
		})
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"busy","at":"2026-12-13T09:41:11.123456Z"}`)

		lookup := &nilUntilTabLedgerLookup{until: 3, row: &LedgerRow{SessionID: "tab-1", Role: "human"}}
		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		// The repost tick is an hour away: only the 1 s-scale poll can re-enter
		// refresh, so the role resolves within the poll cadence, not in 30 s.
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), nil, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			heartbeatDir, attentionDir,
			WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, time.Hour),
			WithTabRecordLedger(lookup),
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- tabWriter.Run(ctx) }()

		gomega.Eventually(func() bool {
			for _, post := range writer.snapshot() {
				if post.record.Role == "worker" {
					return true
				}
			}
			return false
		}, 2*time.Second, 5*time.Millisecond).Should(gomega.BeTrue())

		cancel()
		gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
	})

	ginkgo.It("posts the record with the unresolved role while the ledger lookup fails", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "busy", Entrypoint: "cli",
		})
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"busy","at":"2026-12-13T09:41:11.123456Z"}`)

		lookup := &errUntilTabLedgerLookup{until: 1000000}
		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		// The repost tick is an hour away: only the poll's retryRole runs while
		// the lookup keeps failing.
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), nil, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			heartbeatDir, attentionDir,
			WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, time.Hour),
			WithTabRecordLedger(lookup),
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- tabWriter.Run(ctx) }()

		// An outage must not suppress the record: it posts with the unresolved
		// role, as before the deferral.
		gomega.Eventually(func() []recordedPost {
			return writer.snapshot()
		}, time.Second, 5*time.Millisecond).ShouldNot(gomega.BeEmpty())
		gomega.Expect(writer.snapshot()[0].record.Role).To(gomega.BeEmpty())
		// And the failed lookup must not turn into a per-tick re-post loop: the
		// record posts once, the poll retries only the lookup.
		gomega.Consistently(func() int { return len(writer.snapshot()) },
			60*time.Millisecond, 5*time.Millisecond).Should(gomega.Equal(1))

		cancel()
		gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
	})

	ginkgo.It("settles a hand-opened tab to worker and operator after the 404 retry window is spent", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "busy", Entrypoint: "cli",
		})
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"busy","at":"2026-12-13T09:41:11.123456Z"}`)

		lookup := &nilUntilTabLedgerLookup{until: tabRoleLookupMaxAttempts + 100}
		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		// The repost tick is an hour away: only the poll retries, and they stop
		// at tabRolePollRetries; the record posted with the hand-opened default
		// after the deferral window.
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), nil, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			heartbeatDir, attentionDir,
			WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, time.Hour),
			WithTabRecordLedger(lookup),
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- tabWriter.Run(ctx) }()

		gomega.Eventually(lookup.count, time.Second, 5*time.Millisecond).
			Should(gomega.Equal(tabRolePollRetries))
		// Once the poll retry budget is spent, further polls stop calling the
		// ledger; the 30 s repost tick is what retries after that.
		gomega.Consistently(lookup.count, 100*time.Millisecond, 5*time.Millisecond).
			Should(gomega.Equal(tabRolePollRetries))
		gomega.Expect(writer.snapshot()).NotTo(gomega.BeEmpty())
		// A 404 past the deferral window is a hand-opened tab (no ledger row): its
		// FIRST post carries worker and operator, never a role-less record.
		gomega.Expect(writer.snapshot()[0].record.Role).To(gomega.Equal("worker"))
		gomega.Expect(writer.snapshot()[0].record.Owner).To(gomega.Equal("operator"))

		cancel()
		gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
	})

	ginkgo.It("replaces the hand-opened default when the ledger row arrives late", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "busy", Entrypoint: "cli",
		})
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"busy","at":"2026-12-13T09:41:11.123456Z"}`)

		// Lookups 1-2 (the refresh pair: pending, then the default post) and the
		// poll retries 3-4 answer 404; lookup 5 returns the ledger row.
		lookup := &nilUntilTabLedgerLookup{
			until: 4, row: &LedgerRow{SessionID: "tab-1", Role: "manager"},
		}
		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), nil, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			heartbeatDir, attentionDir,
			WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, time.Hour),
			WithTabRecordLedger(lookup),
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- tabWriter.Run(ctx) }()

		gomega.Eventually(func() string {
			for _, post := range writer.snapshot() {
				if post.record.Role == "manager" {
					return post.record.Owner
				}
			}
			return ""
		}, 2*time.Second, 5*time.Millisecond).Should(gomega.Equal("fleet"))
		gomega.Expect(writer.snapshot()[0].record.Role).To(gomega.Equal("worker"))
		gomega.Expect(writer.snapshot()[0].record.Owner).To(gomega.Equal("operator"))

		cancel()
		gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
	})

	ginkgo.It("posts worker and operator for a hand-opened tab when no ledger lookup is wired", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "busy", Entrypoint: "cli",
		})
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"busy","at":"2026-12-13T09:41:11.123456Z"}`)

		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), nil, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			heartbeatDir, attentionDir,
			WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, time.Hour),
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- tabWriter.Run(ctx) }()

		gomega.Eventually(func() []recordedPost {
			return writer.snapshot()
		}, time.Second, 5*time.Millisecond).ShouldNot(gomega.BeEmpty())
		gomega.Expect(writer.snapshot()[0].record.Role).To(gomega.Equal("worker"))
		gomega.Expect(writer.snapshot()[0].record.Owner).To(gomega.Equal("operator"))

		cancel()
		gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
	})

	ginkgo.It("adopts a live tab and posts its activity from the hook file", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "busy", Entrypoint: "cli",
		})
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"busy","at":"2026-12-13T09:41:11.123456Z"}`)

		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), nil, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			heartbeatDir, attentionDir,
			WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, time.Hour),
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- tabWriter.Run(ctx) }()

		gomega.Eventually(func() []recordedPost {
			return writer.snapshot()
		}, time.Second, 5*time.Millisecond).ShouldNot(gomega.BeEmpty())

		first := writer.snapshot()[0]
		gomega.Expect(first.token).To(gomega.Equal("tok-1"))
		gomega.Expect(first.record.SessionID).To(gomega.Equal("tab-1"))
		gomega.Expect(first.record.SessionType).To(gomega.Equal("tab"))
		gomega.Expect(first.record.Activity).To(gomega.Equal(ObservedActivityBusy))

		cancel()
		gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
	})

	ginkgo.It("re-posts when the activity file changes", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "idle", Entrypoint: "cli",
		})
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"busy","at":"2026-12-13T09:41:11.123456Z"}`)

		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), nil, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			heartbeatDir, attentionDir,
			WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, time.Hour),
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() { _ = tabWriter.Run(ctx) }()

		gomega.Eventually(func() []recordedPost {
			return writer.snapshot()
		}, time.Second, 5*time.Millisecond).ShouldNot(gomega.BeEmpty())

		// The turn ended: the Stop hook rewrites the file. A poll must turn that
		// into a second post rather than waiting for the 30 s re-post.
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"idle","at":"2026-12-13T09:41:12.000000Z"}`)
		gomega.Eventually(func() []ObservedRecord {
			posts := writer.snapshot()
			out := make([]ObservedRecord, 0, len(posts))
			for _, post := range posts {
				out = append(out, post.record)
			}
			return out
		}, time.Second, 5*time.Millisecond).Should(gomega.ContainElement(
			gomega.And(
				gomega.HaveField("Activity", ObservedActivityIdle),
				gomega.HaveField("SessionID", "tab-1"),
			),
		))

		cancel()
	})

	ginkgo.It("re-posts the cached record without re-reading the hook files when nothing changed", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "idle", Entrypoint: "cli",
		})
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"busy","at":"2026-12-13T09:41:11.123456Z"}`)
		eventsPath := filepath.Join(attentionDir, "tab-1"+tabEventsSuffix)
		writeTabFile(attentionDir, "tab-1"+tabEventsSuffix,
			`{"item_id":"q1","type":"close","closed_by":"PreToolUse","ts":2}`+"\n")

		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), nil, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			heartbeatDir, attentionDir,
			WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, time.Hour),
		)

		ctx := context.Background()
		tabWriter.adopt(ctx)
		gomega.Expect(writer.snapshot()).To(gomega.HaveLen(1))
		gomega.Expect(writer.snapshot()[0].record.Closed).NotTo(gomega.BeNil())
		gomega.Expect(writer.snapshot()[0].record.Closed.By).To(gomega.Equal("pane"))

		// Same-size, same-mtime rewrite: the signature cannot see it. A re-post
		// that re-read the files would build the new close word; the cached
		// record keeps the one the signature describes.
		before, err := os.Stat(eventsPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		writeTabFile(attentionDir, "tab-1"+tabEventsSuffix,
			`{"item_id":"q1","type":"close","closed_by":"SessionEnd","ts":2}`+"\n")
		gomega.Expect(os.Chtimes(eventsPath, before.ModTime(), before.ModTime())).To(gomega.Succeed())

		tabWriter.repost(ctx)
		gomega.Expect(writer.snapshot()).To(gomega.HaveLen(2))
		gomega.Expect(writer.snapshot()[1].record.Closed.By).To(gomega.Equal("pane"))

		// A real change (size moves) still goes through refresh.
		writeTabFile(attentionDir, "tab-1"+tabEventsSuffix,
			`{"item_id":"q1","type":"close","closed_by":"SessionEnd","ts":2}`+"\n"+"\n")
		tabWriter.repost(ctx)
		gomega.Expect(writer.snapshot()).To(gomega.HaveLen(3))
		gomega.Expect(writer.snapshot()[2].record.Closed.By).To(gomega.Equal("exit"))
	})

	ginkgo.It("still owns a backgrounded session (kind bg) so its record stays", func() {
		// ⚠️ The record requirement this pins: a bg session registers kind `bg`
		// under the same `cli` entrypoint and keeps its hook files, so the tab
		// record writer posts its observed-state record. Excluding kind `bg` here
		// would leave the session with no record — the heartbeat-only record path
		// covers only non-`cli` entrypoints. The heartbeat poster stamps a bg
		// session anyway (see the poster spec below).
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntryNamed(registryDir, "bg", registryFile{
			PID: os.Getpid(), SessionID: "bg-1", Status: "idle", Entrypoint: "cli", Kind: "bg",
		})
		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), nil, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			ginkgo.GinkgoT().TempDir(), ginkgo.GinkgoT().TempDir(),
			WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, time.Hour),
		)

		tabWriter.adopt(context.Background())
		gomega.Expect(tabWriter.Owns("bg-1")).To(gomega.BeTrue())
	})

	ginkgo.It("never adopts a headless child the wrapper holds", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "child-1", Status: "busy", Entrypoint: "cli",
		})
		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), fakeHeadless{"child-1": true}, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			ginkgo.GinkgoT().TempDir(), ginkgo.GinkgoT().TempDir(),
			WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, time.Hour),
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() { _ = tabWriter.Run(ctx) }()

		gomega.Consistently(func() []recordedPost {
			return writer.snapshot()
		}, 100*time.Millisecond, 10*time.Millisecond).Should(gomega.BeEmpty())
	})
})

// fakeHeadless answers Headless for a fixed set.
type fakeHeadless map[string]bool

func (f fakeHeadless) Headless(_ context.Context, sessionID string) bool { return f[sessionID] }

var _ = ginkgo.Describe("HeartbeatPoster with tab records", func() {
	ginkgo.It("stops stamping an interactive tab the writer owns and keeps stamping a headless child", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntryNamed(dir, "tab", registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "idle", Entrypoint: "cli",
		})
		writeRegistryEntryNamed(dir, "child", registryFile{
			PID: os.Getpid(), SessionID: "child-1", Status: "idle", Entrypoint: "sdk-cli",
		})

		client := &recordingHeartbeatClient{seen: make(chan struct{}, 8)}
		poster := NewHeartbeatPoster(
			NewSessionRegistry(dir), client, nil, time.Hour, WithTabRecords(fakeTabOwner{"tab-1": true}),
		)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- poster.Run(ctx) }()

		gomega.Eventually(func() []HeartbeatRow {
			return client.snapshot()
		}, time.Second, 5*time.Millisecond).Should(gomega.HaveLen(1))

		rows := client.snapshot()
		gomega.Expect(rows[0].SessionID).To(gomega.Equal("child-1"))

		cancel()
		gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
	})

	ginkgo.It("keeps stamping a tab whose record bind has not succeeded", func() {
		// ⚠️ The defect this covers: skipping on the entrypoint alone would leave a
		// tab invisible to BOTH paths when its token bind failed — the writer posts
		// nothing (no token) and the poster stamps nothing (skipped). The poster
		// must skip only a tab the writer actually owns.
		dir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntryNamed(dir, "tab", registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "idle", Entrypoint: "cli",
		})

		client := &recordingHeartbeatClient{seen: make(chan struct{}, 8)}
		poster := NewHeartbeatPoster(
			NewSessionRegistry(dir), client, nil, time.Hour, WithTabRecords(fakeTabOwner{}),
		)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- poster.Run(ctx) }()

		gomega.Eventually(func() []HeartbeatRow {
			return client.snapshot()
		}, time.Second, 5*time.Millisecond).Should(gomega.HaveLen(1))
		gomega.Expect(client.snapshot()[0].SessionID).To(gomega.Equal("tab-1"))

		cancel()
		gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
	})

	ginkgo.It("keeps stamping a backgrounded session the tab record writer owns while skipping the tab it owns", func() {
		// The regression this covers: the tab writer owns both an interactive tab
		// and a backgrounded session (kind bg, same cli entrypoint), so the poster
		// skipped both. A tab's record carries its state; a bg session's only
		// liveness channel is the heartbeat row — the holder scan cannot see the
		// bg-spare process (its argv carries no session id) — so the poster must
		// stamp the bg session and still skip the interactive tab.
		dir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntryNamed(dir, "bg", registryFile{
			PID: os.Getpid(), SessionID: "bg-1", Status: "idle", Entrypoint: "cli", Kind: "bg",
		})
		writeRegistryEntryNamed(dir, "tab", registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "idle", Entrypoint: "cli", Kind: "interactive",
		})
		registry := NewSessionRegistry(dir)
		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		tabWriter := NewTabRecordWriter(
			registry, nil, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			ginkgo.GinkgoT().TempDir(), ginkgo.GinkgoT().TempDir(),
			WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, time.Hour),
		)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() { _ = tabWriter.Run(ctx) }()
		gomega.Eventually(func() bool {
			return tabWriter.Owns("bg-1") && tabWriter.Owns("tab-1")
		}, time.Second, 5*time.Millisecond).Should(gomega.BeTrue())

		client := &recordingHeartbeatClient{seen: make(chan struct{}, 8)}
		poster := NewHeartbeatPoster(registry, client, nil, time.Hour, WithTabRecords(tabWriter))
		done := make(chan error, 1)
		go func() { done <- poster.Run(ctx) }()

		gomega.Eventually(func() []HeartbeatRow {
			return client.snapshot()
		}, time.Second, 5*time.Millisecond).Should(gomega.HaveLen(1))
		gomega.Expect(client.snapshot()[0].SessionID).To(gomega.Equal("bg-1"))

		cancel()
		gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
	})
})

// fakeTabOwner answers Owns for a fixed set.
type fakeTabOwner map[string]bool

func (f fakeTabOwner) Owns(sessionID string) bool { return f[sessionID] }

var _ = ginkgo.Describe("TabRecordWriter.Owns", func() {
	ginkgo.It("is false until the token bind succeeds, then true", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "busy", Entrypoint: "cli",
		})
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json", `{"state":"busy"}`)

		bound := false
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), nil,
			&recordingRecordWriter{seen: make(chan struct{}, 8)},
			func(context.Context, string) (string, error) {
				if !bound {
					return "", stderrors.New("bind failed")
				}
				return "tok-1", nil
			},
			heartbeatDir, attentionDir,
		)
		ctx := context.Background()

		tabWriter.ensure(ctx, "tab-1")
		gomega.Expect(tabWriter.Owns("tab-1")).To(gomega.BeFalse())

		bound = true
		tabWriter.ensure(ctx, "tab-1")
		gomega.Expect(tabWriter.Owns("tab-1")).To(gomega.BeTrue())
	})

	ginkgo.It("is false for a session the writer never adopted", func() {
		tabWriter := NewTabRecordWriter(nil, nil, nil, nil, "", "")
		gomega.Expect(tabWriter.Owns("unknown")).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("readStableTabHookState", func() {
	stableRead := func() (*TabHeartbeat, bool, *TabOpenItem, *TabCloseLine) {
		return &TabHeartbeat{State: "busy"}, true, nil, nil
	}

	ginkgo.It("returns after one read when the signature is stable", func() {
		calls := 0
		state := readStableTabHookState(
			func() string { calls++; return "same" },
			stableRead,
		)
		gomega.Expect(state.signature).To(gomega.Equal("same"))
		gomega.Expect(state.hasHeartbeat).To(gomega.BeTrue())
		gomega.Expect(state.heartbeat.State).To(gomega.Equal("busy"))
		gomega.Expect(calls).To(gomega.Equal(2))
	})

	ginkgo.It("re-reads and stores the later signature when a write lands during the read", func() {
		signatures := []string{"before", "after", "after", "after"}
		index := 0
		reads := 0
		state := readStableTabHookState(
			func() string { s := signatures[index]; index++; return s },
			func() (*TabHeartbeat, bool, *TabOpenItem, *TabCloseLine) {
				reads++
				return &TabHeartbeat{State: "busy"}, true, nil, nil
			},
		)
		gomega.Expect(state.signature).To(gomega.Equal("after"))
		gomega.Expect(reads).To(gomega.Equal(2))
	})

	ginkgo.It("stores the last pre-read signature when the files never settle", func() {
		calls := 0
		state := readStableTabHookState(
			func() string { calls++; return strconv.Itoa(calls) },
			stableRead,
		)
		// Attempt 1: before 1, after 2. Attempt 2: before 3, after 4. Attempt 3:
		// before 5, after 6. The stored signature is the last pre-read value, so
		// the next poll sees the difference and re-posts.
		gomega.Expect(state.signature).To(gomega.Equal(strconv.Itoa(2*tabRecordReadAttempts - 1)))
		gomega.Expect(calls).To(gomega.Equal(2 * tabRecordReadAttempts))
	})

	ginkgo.It("brackets a real read so the stored signature describes the files", func() {
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json", `{"state":"busy"}`)
		tabWriter := NewTabRecordWriter(nil, nil, nil, nil, heartbeatDir, attentionDir)
		state := tabWriter.readTabHookState("tab-1")
		gomega.Expect(state.heartbeat).NotTo(gomega.BeNil())
		gomega.Expect(state.heartbeat.State).To(gomega.Equal("busy"))
		gomega.Expect(state.signature).To(gomega.Equal(tabWriter.signature("tab-1")))
	})
})

// refusingRecordWriter refuses one token with ErrNotSessionWriter (the store's
// 403) and accepts every other, recording the accepted posts.
type refusingRecordWriter struct {
	refused string
	mutex   sync.Mutex
	posts   []recordedPost
	seen    chan struct{}
}

func (w *refusingRecordWriter) Post(_ context.Context, token string, record ObservedRecord) error {
	if token == w.refused {
		return fmt.Errorf(
			"session record write for %q was refused: %w", record.SessionID, ErrNotSessionWriter,
		)
	}
	w.mutex.Lock()
	w.posts = append(w.posts, recordedPost{token: token, record: record})
	w.mutex.Unlock()
	select {
	case w.seen <- struct{}{}:
	default:
	}
	return nil
}

func (w *refusingRecordWriter) snapshot() []recordedPost {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	out := make([]recordedPost, len(w.posts))
	copy(out, w.posts)
	return out
}

var _ = ginkgo.Describe("TabRecordWriter token re-bind on 403", func() {
	// ⚠️ A 403 means the binding this writer holds was replaced. Retrying the
	// old token can never succeed; without a re-bind the session stays refused
	// until a daemon restart (measured: f196f0e1 42 refusal lines over 32 min,
	// 5537e816 164 over 4.5 h, both healed only by a restart).
	ginkgo.It("re-binds the token on a 403 refusal and posts again with the new one", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "busy", Entrypoint: "cli",
		})
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"busy","at":"2026-12-13T09:41:11.123456Z"}`)

		var buf bytes.Buffer
		previous := log.Writer()
		log.SetOutput(&buf)
		defer log.SetOutput(previous)

		writer := &refusingRecordWriter{refused: "tok-1", seen: make(chan struct{}, 8)}
		var binds atomic.Int32
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), nil, writer,
			func(context.Context, string) (string, error) {
				return fmt.Sprintf("tok-%d", binds.Add(1)), nil
			},
			heartbeatDir, attentionDir,
			WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, time.Hour),
		)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- tabWriter.Run(ctx) }()

		gomega.Eventually(func() []recordedPost {
			return writer.snapshot()
		}, time.Second, 5*time.Millisecond).ShouldNot(gomega.BeEmpty())

		cancel()
		gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))

		gomega.Expect(writer.snapshot()[0].token).To(gomega.Equal("tok-2"))
		gomega.Expect(binds.Load()).To(gomega.Equal(int32(2)))
		gomega.Expect(buf.String()).To(gomega.ContainSubstring("tab session tab-1 record post refused (403)"))
		gomega.Expect(buf.String()).To(gomega.ContainSubstring("tab session tab-1 record token re-bound after 403 refusal"))
		gomega.Expect(buf.String()).NotTo(gomega.ContainSubstring("record post failed"))
	})

	// The re-bound token must survive this process: the local record still holds
	// the token persisted at spawn, so the next daemon's Adopt posts the exited
	// record with that stale token and the store refuses it 403.
	ginkgo.It("persists the re-bound token so a successor's adopt posts it", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "busy", Entrypoint: "cli",
		})
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"busy","at":"2026-12-13T09:41:11.123456Z"}`)

		storeDir := ginkgo.GinkgoT().TempDir()
		store := NewSessionStore(storeDir)
		gomega.Expect(os.MkdirAll(filepath.Join(storeDir, "tab-1"), 0o700)).To(gomega.Succeed())
		gomega.Expect(store.Save(context.Background(), SessionRecord{
			ID: "tab-1", RecordToken: "tok-0", Options: SpawnOptions{Mode: "headless"},
		})).To(gomega.Succeed())

		writer := &refusingRecordWriter{refused: "tok-1", seen: make(chan struct{}, 8)}
		var binds atomic.Int32
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), nil, writer,
			func(context.Context, string) (string, error) {
				return fmt.Sprintf("tok-%d", binds.Add(1)), nil
			},
			heartbeatDir, attentionDir,
			WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, time.Hour),
			WithTabRecordStore(store),
		)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- tabWriter.Run(ctx) }()

		gomega.Eventually(func() []recordedPost {
			return writer.snapshot()
		}, time.Second, 5*time.Millisecond).ShouldNot(gomega.BeEmpty())
		cancel()
		gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))

		persisted, err := store.Load(ctx, "tab-1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(persisted.RecordToken).To(gomega.Equal("tok-2"))
		gomega.Expect(persisted.SessionType).To(gomega.Equal("tab"))

		exited := &recordingSessionRecordWriter{}
		s := &supervisor{store: store, recordWriter: exited}
		_, err = s.Adopt(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(exited.snapshot()).To(gomega.HaveLen(1))
		gomega.Expect(exited.snapshot()[0].SessionType).To(gomega.Equal("tab"))
		gomega.Expect(exited.snapshot()[0].Activity).To(gomega.Equal(ObservedActivityExited))
		gomega.Expect(exited.tokens).To(gomega.ConsistOf("tok-2"))
	})
})

var _ = ginkgo.Describe("TabRecordWriter question state wiring", func() {
	ginkgo.It("keeps the question open in the posted record across a machine message", func() {
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"idle","at":"2026-12-13T09:41:11.123456Z"}`)
		transcriptDir := ginkgo.GinkgoT().TempDir()
		transcript := filepath.Join(transcriptDir, "tab-1.jsonl")
		writeTabFile(transcriptDir, "tab-1.jsonl",
			promptLine(time.Unix(1765500000, 0), "turn-machine", "<system-reminder>x</system-reminder>")+"\n")
		writeTabFile(attentionDir, "tab-1.events.jsonl", strings.Join([]string{
			`{"type":"open","item_id":"hash-1","kind":"question","event":"Stop","detail":"pick — 1. X · 2. Y","ts":1765500000,"transcript":` + jsonString(transcript) + `}`,
			`{"item_id":"hash-1","closed_by":"UserPromptSubmit","forward":false,"ts":1765500000.5}`,
		}, "\n")+"\n")

		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		tabWriter := NewTabRecordWriter(
			nil, nil, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			heartbeatDir, attentionDir,
		)
		tabWriter.ensure(context.Background(), "tab-1")

		posts := writer.snapshot()
		gomega.Expect(posts).NotTo(gomega.BeEmpty())
		gomega.Expect(posts[0].record.Question).NotTo(gomega.BeNil())
		gomega.Expect(posts[0].record.Question.ID).To(gomega.Equal("tab-1:closer:1765500000.000000"))
		gomega.Expect(posts[0].record.Closed).To(gomega.BeNil())
	})

	ginkgo.It("posts hook-permission while a live hook holds the prompt and pane after release", func() {
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"waiting-on-operator","at":"2026-12-13T09:41:11.123456Z"}`)
		writeTabFile(attentionDir, "tab-1.open.json",
			`{"item_id":"hash-1","kind":"permission","detail":"Bash: git push","tool_name":"Bash","tool_use_id":"toolu_1","event":"PermissionRequest","ts":1765500000.5}`)

		var held atomic.Bool
		held.Store(true)
		var claimedItem string
		lookup := func(_ context.Context, itemID string) bool {
			claimedItem = itemID
			return held.Load()
		}
		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		tabWriter := NewTabRecordWriter(
			nil, nil, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			heartbeatDir, attentionDir,
			WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, time.Hour),
			WithTabRecordHookClaims(lookup),
		)
		ctx := context.Background()
		tabWriter.ensure(ctx, "tab-1")

		posts := writer.snapshot()
		gomega.Expect(posts).NotTo(gomega.BeEmpty())
		gomega.Expect(posts[0].record.Question).NotTo(gomega.BeNil())
		gomega.Expect(posts[0].record.Question.Channel).To(gomega.Equal(ObservedChannelHookPermission))
		gomega.Expect(claimedItem).To(gomega.Equal("hash-1"))

		// The claim is released without any hook file changing; the poll sees it
		// and re-posts the prompt with the pane channel.
		held.Store(false)
		tabWriter.poll(ctx)
		posts = writer.snapshot()
		gomega.Expect(posts).To(gomega.HaveLen(2))
		gomega.Expect(posts[1].record.Question).NotTo(gomega.BeNil())
		gomega.Expect(posts[1].record.Question.Channel).To(gomega.Equal(ObservedChannelPane))
	})

	ginkgo.It("ends the question when an operator prompt preceded a supersede-by-idle close", func() {
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"idle","at":"2026-12-13T09:41:11.123456Z"}`)
		transcriptDir := ginkgo.GinkgoT().TempDir()
		transcript := filepath.Join(transcriptDir, "tab-1.jsonl")
		// The operator prompt started the turn; the Stop close comes two minutes later.
		writeTabFile(transcriptDir, "tab-1.jsonl",
			promptLine(time.Unix(1765500000, 0), "turn-op", "approve: create vault task")+"\n")
		writeTabFile(attentionDir, "tab-1.events.jsonl", strings.Join([]string{
			`{"type":"open","item_id":"hash-1","kind":"question","event":"Stop","detail":"pick — 1. X · 2. Y","ts":1765500000,"transcript":` + jsonString(transcript) + `}`,
			`{"item_id":"hash-1","closed_by":"SupersededByNewItem","superseded_by":"idle-1","ts":1765500120}`,
			`{"type":"open","item_id":"idle-1","kind":"idle","event":"Stop","ts":1765500120}`,
		}, "\n")+"\n")

		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		tabWriter := NewTabRecordWriter(
			nil, nil, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			heartbeatDir, attentionDir,
		)
		tabWriter.ensure(context.Background(), "tab-1")

		posts := writer.snapshot()
		gomega.Expect(posts).NotTo(gomega.BeEmpty())
		gomega.Expect(posts[0].record.Question).To(gomega.BeNil())
		gomega.Expect(posts[0].record.Closed).NotTo(gomega.BeNil())
		gomega.Expect(posts[0].record.Closed.By).To(gomega.Equal("replaced"))
		gomega.Expect(posts[0].record.Closed.QuestionID).To(gomega.Equal("tab-1:closer:1765500000.000000"))
	})
})
