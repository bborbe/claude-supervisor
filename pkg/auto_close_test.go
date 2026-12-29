// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"fmt"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// closableSource is a FlaggedRowSource that also answers ClosableRows, which is
// the shape the tick's auto-close pass type-asserts for.
type closableSource struct {
	rows []ClosableRow
	err  error
}

func (closableSource) Rows(context.Context) ([]FlaggedRow, error) { return nil, nil }

func (s closableSource) ClosableRows(context.Context) ([]ClosableRow, error) {
	return s.rows, s.err
}

// rowsOnlySource implements FlaggedRowSource and NOT ClosableRowSource, so the
// pass must decline rather than guess a candidate set.
type rowsOnlySource struct{}

func (rowsOnlySource) Rows(context.Context) ([]FlaggedRow, error) { return nil, nil }

// recordingCloser records every guarded close and answers one fixed result, so a
// test asserts both the call set and what the tick logged.
type recordingCloser struct {
	calls  []string
	result string
	detail string
}

func (r *recordingCloser) CloseGuarded(_ context.Context, kind, sessionID string) (string, string) {
	r.calls = append(r.calls, kind+":"+sessionID)
	return r.result, r.detail
}

var _ = ginkgo.Describe("the tick's held and deferred auto-close", func() {
	var (
		ctx    context.Context
		lines  []string
		closer *recordingCloser
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		lines = nil
		closer = &recordingCloser{result: "closed", detail: "wrapper child s1 stopped (it was idle)"}
	})

	tick := func(source FlaggedRowSource, autoClose AutoCloser) *FlaggedTick {
		return &FlaggedTick{
			Source:    source,
			AutoClose: autoClose,
			OwnVault:  DaemonVault{Name: "private-personal"},
			Logf: func(format string, args ...any) {
				lines = append(lines, fmt.Sprintf(format, args...))
			},
		}
	}

	ginkgo.It("closes every closable row in this vault and logs one line each", func() {
		source := closableSource{rows: []ClosableRow{
			{Kind: "task", Vault: "private-personal", Name: "Held", SessionID: "s1", Reason: "hold"},
			{Kind: "goal", Vault: "private-personal", Name: "Deferred", SessionID: "s2", Reason: "deferred"},
		}}

		tick(source, closer).closeHeldAndDeferred(ctx)

		gomega.Expect(closer.calls).To(gomega.Equal([]string{"task:s1", "goal:s2"}))
		gomega.Expect(lines).To(gomega.HaveLen(2))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("kind=task"))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("reason=hold"))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("result=closed"))
		gomega.Expect(lines[1]).To(gomega.ContainSubstring("kind=goal"))
		gomega.Expect(lines[1]).To(gomega.ContainSubstring("reason=deferred"))
	})

	ginkgo.It("skips a row from another vault family", func() {
		source := closableSource{rows: []ClosableRow{
			{Kind: "task", Vault: "seibert-brogrammers", Name: "Foreign", SessionID: "s9", Reason: "hold"},
		}}

		tick(source, closer).closeHeldAndDeferred(ctx)

		gomega.Expect(closer.calls).To(gomega.BeEmpty())
		gomega.Expect(lines).To(gomega.BeEmpty())
	})

	ginkgo.It("logs a refusal with its token, and retries it on the next pass", func() {
		source := closableSource{rows: []ClosableRow{
			{Kind: "task", Vault: "private-personal", Name: "Held", SessionID: "s1", Reason: "hold"},
		}}
		closer.result = "refused:busy-target"
		closer.detail = "wrapper child s1 is busy with 1 pending turn(s), not idle"
		subject := tick(source, closer)

		subject.closeHeldAndDeferred(ctx)
		subject.closeHeldAndDeferred(ctx)

		gomega.Expect(closer.calls).To(gomega.HaveLen(2))
		gomega.Expect(lines).To(gomega.HaveLen(2))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("result=refused:busy-target"))
	})

	ginkgo.DescribeTable("logs each guard's own refusal token verbatim",
		func(token string) {
			source := closableSource{rows: []ClosableRow{
				{Kind: "task", Vault: "private-personal", Name: "Held", SessionID: "s1", Reason: "hold"},
			}}
			closer.result = "refused:" + token
			closer.detail = "refused by the " + token + " guard"

			tick(source, closer).closeHeldAndDeferred(ctx)

			gomega.Expect(closer.calls).To(gomega.HaveLen(1))
			gomega.Expect(lines).To(gomega.HaveLen(1))
			gomega.Expect(lines[0]).To(gomega.ContainSubstring("result=refused:" + token))
		},
		ginkgo.Entry("gate-held", "gate-held"),
		ginkgo.Entry("busy-target", "busy-target"),
		ginkgo.Entry("live-workers", "live-workers"),
		ginkgo.Entry("liveness-unknown", "liveness-unknown"),
		ginkgo.Entry("close-worker-unrunnable", "close-worker-unrunnable"),
	)

	ginkgo.It("does nothing with no closer wired", func() {
		source := closableSource{rows: []ClosableRow{
			{Kind: "task", Vault: "private-personal", Name: "Held", SessionID: "s1", Reason: "hold"},
		}}

		tick(source, nil).closeHeldAndDeferred(ctx)

		gomega.Expect(lines).To(gomega.BeEmpty())
	})

	ginkgo.It("does nothing when the source cannot answer ClosableRows", func() {
		tick(rowsOnlySource{}, closer).closeHeldAndDeferred(ctx)

		gomega.Expect(closer.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("names an unreadable candidate set instead of treating it as empty", func() {
		source := closableSource{err: stderrors.New("vault-api unavailable")}

		tick(source, closer).closeHeldAndDeferred(ctx)

		gomega.Expect(closer.calls).To(gomega.BeEmpty())
		gomega.Expect(lines).To(gomega.HaveLen(1))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("auto-close read failed"))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("vault-api unavailable"))
	})
})

var _ = ginkgo.Describe("ClosableRows", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() { ctx = context.Background() })

	source := func(client VaultAPIClient, children ...Session) VaultAPIFlaggedRowsSource {
		return VaultAPIFlaggedRowsSource{
			Client:     client,
			Supervisor: nativeSupervisor{children: children},
			Registry:   &scriptedRegistry{},
		}
	}

	ginkgo.It("returns a live row at status hold", func() {
		client := fakeVaultAPI{all: map[string][]VaultAPIRow{"task": {
			{ID: "t1", Title: "Held", Status: "hold", Vault: "private-personal", SessionID: "s1"},
		}}}

		rows, err := source(client, Session{ID: "s1", State: StateIdle}).ClosableRows(ctx)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Reason).To(gomega.Equal("hold"))
		gomega.Expect(rows[0].SessionID).To(gomega.Equal("s1"))
	})

	ginkgo.It("returns a live row deferred beyond the floor", func() {
		deferDate := time.Now().Add(time.Hour).Format(time.RFC3339)
		client := fakeVaultAPI{
			all: map[string][]VaultAPIRow{"task": {
				{ID: "t1", Title: "Deferred", Status: "in_progress", Vault: "private-personal",
					SessionID: "s1", DeferDate: deferDate},
			}},
		}

		rows, err := source(client, Session{ID: "s1", State: StateIdle}).ClosableRows(ctx)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Reason).To(gomega.Equal("deferred"))
	})

	ginkgo.It("leaves a row deferred within the floor alone", func() {
		deferDate := time.Now().Add(5 * time.Minute).Format(time.RFC3339)
		client := fakeVaultAPI{
			all: map[string][]VaultAPIRow{"task": {
				{ID: "t1", Title: "Soon", Status: "in_progress", Vault: "private-personal",
					SessionID: "s1", DeferDate: deferDate},
			}},
		}

		rows, err := source(client, Session{ID: "s1", State: StateIdle}).ClosableRows(ctx)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.BeEmpty())
	})

	ginkgo.It("does not offer a row whose session is not live", func() {
		exitCode := 0
		client := fakeVaultAPI{all: map[string][]VaultAPIRow{"task": {
			{ID: "t1", Title: "Held", Status: "hold", Vault: "private-personal", SessionID: "s1"},
		}}}

		rows, err := source(client,
			Session{ID: "s1", State: StateExited, ExitCode: &exitCode},
		).ClosableRows(ctx)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.BeEmpty())
	})

	ginkgo.It("does not offer a row with no recorded session", func() {
		client := fakeVaultAPI{all: map[string][]VaultAPIRow{"task": {
			{ID: "t1", Title: "Held", Status: "hold", Vault: "private-personal"},
		}}}

		rows, err := source(client).ClosableRows(ctx)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.BeEmpty())
	})

	ginkgo.It("returns a live topic deferred beyond the floor from its list projection", func() {
		client := fakeVaultAPI{all: map[string][]VaultAPIRow{"topic": {
			{
				ID: "p1", Title: "Deferred Topic", Status: "in_progress", Vault: "private-personal",
				SessionID: "s1", DeferDate: time.Now().Add(3 * time.Hour).Format(time.RFC3339),
			},
		}}}

		rows, err := source(client, Session{ID: "s1", State: StateIdle}).ClosableRows(ctx)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Kind).To(gomega.Equal("topic"))
		gomega.Expect(rows[0].Reason).To(gomega.Equal("deferred"))
	})

	ginkgo.It("returns a live goal deferred beyond the floor from its list projection", func() {
		client := fakeVaultAPI{all: map[string][]VaultAPIRow{"goal": {
			{
				ID: "g1", Title: "Deferred Goal", Status: "in_progress", Vault: "private-personal",
				SessionID: "s1", DeferDate: time.Now().Add(2 * time.Hour).Format(time.RFC3339),
			},
		}}}

		rows, err := source(client, Session{ID: "s1", State: StateIdle}).ClosableRows(ctx)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Kind).To(gomega.Equal("goal"))
		gomega.Expect(rows[0].Reason).To(gomega.Equal("deferred"))
	})
})

type fixedRegistry []RegistryEntry

func (f fixedRegistry) Entries(context.Context) ([]RegistryEntry, error) { return f, nil }

type fixedDetached struct {
	ids map[string]bool
	err error
}

func (f fixedDetached) Detached(context.Context) (map[string]bool, error) { return f.ids, f.err }

var _ = ginkgo.Describe("the tick's close of finished sessions", func() {
	var (
		closer *recordingCloser
		lines  []string
		tick   *FlaggedTick
	)

	ginkgo.BeforeEach(func() {
		lines = nil
		closer = &recordingCloser{result: "closed"}
		tick = &FlaggedTick{
			Source: closableSource{rows: []ClosableRow{
				{Kind: "task", Vault: "v", Name: "Detached", SessionID: "gone", Reason: "finished"},
				{Kind: "task", Vault: "v", Name: "In a tab", SessionID: "tab", Reason: "finished"},
				{Kind: "task", Vault: "v", Name: "Held", SessionID: "held", Reason: "hold"},
			}},
			AutoClose:        closer,
			DetachedSessions: fixedDetached{ids: map[string]bool{"gone": true}},
			OwnVault:         DaemonVault{Name: "v"},
			Logf:             func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) },
		}
	})

	ginkgo.It("closes one no terminal shows and leaves one in an open tab", func() {
		tick.closeHeldAndDeferred(context.Background())
		gomega.Expect(closer.calls).To(gomega.Equal([]string{"task:gone", "task:held"}))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("reason=finished result=closed"))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("not asked: no terminal shows the session"))
	})

	ginkgo.It("keeps every finished session when it cannot tell, and still closes the rest", func() {
		tick.DetachedSessions = fixedDetached{err: stderrors.New("ps failed")}
		tick.closeHeldAndDeferred(context.Background())
		gomega.Expect(closer.calls).To(gomega.Equal([]string{"task:held"}))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("ps failed"))

		closer.calls = nil
		tick.DetachedSessions = nil
		tick.closeHeldAndDeferred(context.Background())
		gomega.Expect(closer.calls).To(gomega.Equal([]string{"task:held"}))
	})
})

var _ = ginkgo.Describe("DtachDetachedSessions", func() {
	const table = `10 1  ??      dtach -A /tmp/a.sock -r winch cc-private
11 10 ttys001 claude --resume a
20 1  ??      dtach -A /tmp/b.sock -r winch cc-private
21 20 ttys002 claude --resume b
22 1  ttys003 dtach -a /tmp/b.sock -r ctrl_l
31 1  ttys004 claude --resume c
41 11 ??      /bin/zsh -c claude --print
42 41 ??      claude --print
`
	sessions := func(err error) DtachDetachedSessions {
		return DtachDetachedSessions{
			Registry: fixedRegistry{
				{PID: 11, SessionID: "detached"}, {PID: 21, SessionID: "reattached"},
				{PID: 31, SessionID: "no-dtach"}, {PID: 42, SessionID: "started-inside-a"},
				{PID: 99, SessionID: "stale"},
			},
			Processes: func(context.Context) (DtachSnapshot, error) { return ParseDtachProcs(table), err },
		}
	}

	ginkgo.It("names only a session dtach holds with no client", func() {
		ids, err := sessions(nil).Detached(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ids).To(gomega.Equal(map[string]bool{"detached": true}))
	})

	ginkgo.It("reports an unreadable process table", func() {
		_, err := sessions(stderrors.New("ps failed")).Detached(context.Background())
		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})
