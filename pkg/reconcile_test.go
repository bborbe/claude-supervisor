// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("DecideReconcile", func() {
	ginkgo.DescribeTable("one row's wanted state against its actual state",
		func(facts ReconcileFacts, want ReconcileAction) {
			gomega.Expect(DecideReconcile(facts)).To(gomega.Equal(want))
		},
		ginkgo.Entry("running true and absent opens",
			ReconcileFacts{Running: true, RunningSet: true, Actual: RowActualAbsent},
			ReconcileOpen),
		ginkgo.Entry("running true and live does nothing",
			ReconcileFacts{Running: true, RunningSet: true, Actual: RowActualLive},
			ReconcileNoop),
		ginkgo.Entry("running true and unknown does nothing",
			ReconcileFacts{Running: true, RunningSet: true, Actual: RowActualUnknown},
			ReconcileNoop),
		ginkgo.Entry("running false and live closes",
			ReconcileFacts{Running: false, RunningSet: true, Actual: RowActualLive},
			ReconcileClose),
		ginkgo.Entry("running false and absent does nothing",
			ReconcileFacts{Running: false, RunningSet: true, Actual: RowActualAbsent},
			ReconcileNoop),
		ginkgo.Entry("running false and unknown does nothing",
			ReconcileFacts{Running: false, RunningSet: true, Actual: RowActualUnknown},
			ReconcileNoop),
		ginkgo.Entry("no running key does nothing",
			ReconcileFacts{RunningSet: false, Actual: RowActualAbsent},
			ReconcileNoop),
		ginkgo.Entry("no running key with a live session does nothing",
			ReconcileFacts{RunningSet: false, Actual: RowActualLive},
			ReconcileNoop),
		ginkgo.Entry("a held row with a live session closes",
			ReconcileFacts{Running: true, RunningSet: true, Actual: RowActualLive, HoldOrDeferred: true},
			ReconcileClose),
		ginkgo.Entry("a held row with no session does not open",
			ReconcileFacts{Running: true, RunningSet: true, Actual: RowActualAbsent, HoldOrDeferred: true},
			ReconcileNoop),
		ginkgo.Entry("a held row with an unknown state does nothing",
			ReconcileFacts{Running: true, RunningSet: true, Actual: RowActualUnknown, HoldOrDeferred: true},
			ReconcileNoop),
	)
})

// reconcileFakeVaultCLI answers `vault-cli <kind> get -- <name> <key>` from a
// fixed per-key value map. A missing key answers empty (vault-cli's own answer
// for an absent frontmatter key); a missing page answers an error.
type reconcileFakeVaultCLI struct {
	fields map[string]string
	err    error
	calls  []string
}

func (f *reconcileFakeVaultCLI) Run(
	_ context.Context, _ string, args ...string,
) ([]byte, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	if f.err != nil {
		return nil, f.err
	}
	key := ""
	if len(args) > 0 {
		key = args[len(args)-1]
	}
	return []byte(f.fields[key] + "\n"), nil
}

// reconcileFakeLiveness answers one fixed actual state, or an error.
type reconcileFakeLiveness struct {
	actual RowActual
	err    error
	calls  []string
}

func (l *reconcileFakeLiveness) Actual(
	_ context.Context, kind, name, sessionID string,
) (RowActual, error) {
	l.calls = append(l.calls, kind+":"+name+":"+sessionID)
	return l.actual, l.err
}

// reconcileFakeCloser records every close and answers one fixed token.
type reconcileFakeCloser struct {
	calls  []string
	token  string
	detail string
}

func (c *reconcileFakeCloser) CloseStopGuarded(
	_ context.Context, kind, sessionID string,
) (string, string) {
	c.calls = append(c.calls, kind+":"+sessionID)
	return c.token, c.detail
}

// reconcileFakeOpen records every open batch and answers one fixed verdict.
type reconcileFakeOpen struct {
	rows     [][]OpenRow
	verdicts []OpenVerdict
}

func (o *reconcileFakeOpen) OpenRequest(
	ctx context.Context, rows []OpenRow, callerSessionID string,
) []OpenVerdict {
	return o.OpenTick(ctx, rows)
}

func (o *reconcileFakeOpen) OpenTick(_ context.Context, rows []OpenRow) []OpenVerdict {
	o.rows = append(o.rows, rows)
	if len(o.verdicts) > 0 {
		return o.verdicts
	}
	return []OpenVerdict{{
		Kind: rows[0].Kind, Vault: rows[0].Vault, Name: rows[0].Name,
		Branch: OpenBranchCreate, SessionID: "new-session",
	}}
}

var _ = ginkgo.Describe("ReconcileSurface", func() {
	var (
		ctx      context.Context
		cli      *reconcileFakeVaultCLI
		liveness *reconcileFakeLiveness
		closer   *reconcileFakeCloser
		opener   *reconcileFakeOpen
		lines    []string
		surface  *ReconcileSurface
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		cli = &reconcileFakeVaultCLI{fields: map[string]string{
			"status": "in_progress", "claude_session_id": "sid-1", "running": "true",
		}}
		liveness = &reconcileFakeLiveness{actual: RowActualAbsent}
		closer = &reconcileFakeCloser{token: "closed", detail: "closed"}
		opener = &reconcileFakeOpen{}
		lines = nil
		surface = &ReconcileSurface{
			Vaults:   fixedVaultLister{vaults: []Vault{{Name: "private-personal", Path: "/vault"}}},
			OwnVault: DaemonVault{Name: "private-personal"},
			Liveness: liveness,
			Open:     opener,
			Closer:   closer,
			VaultCLI: cli,
			Now:      fixedNow(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)),
			Logf: func(format string, args ...any) {
				lines = append(lines, strings.TrimSpace(fmt.Sprintf(format, args...)))
			},
		}
	})

	serve := func(body string) ReconcileResult {
		raw, err := surface.Serve(ctx, []byte(body))
		gomega.Expect(err).To(gomega.BeNil())
		var result ReconcileResult
		gomega.Expect(json.Unmarshal(raw, &result)).To(gomega.Succeed())
		return result
	}

	ginkgo.It("opens a running row with no live session and bypasses the tick guard", func() {
		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Action).To(gomega.Equal("open"))
		gomega.Expect(result.Result).To(gomega.Equal(ReconcileResultOpened))
		gomega.Expect(result.Detail).To(gomega.ContainSubstring("new-session"))
		gomega.Expect(opener.rows).To(gomega.HaveLen(1))
		gomega.Expect(opener.rows[0]).To(gomega.HaveLen(1))
		gomega.Expect(opener.rows[0][0].Name).To(gomega.Equal("T"))
		gomega.Expect(closer.calls).To(gomega.BeEmpty())
		gomega.Expect(lines).To(gomega.HaveLen(1))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("job=reconcile"))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring(`name="T"`))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("result=opened"))
	})

	ginkgo.It("closes a stopped row with a live session through the close guards", func() {
		cli.fields["running"] = "false"
		liveness.actual = RowActualLive

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Action).To(gomega.Equal("close"))
		gomega.Expect(result.Result).To(gomega.Equal(ReconcileResultClosed))
		gomega.Expect(closer.calls).To(gomega.Equal([]string{"task:sid-1"}))
		gomega.Expect(opener.rows).To(gomega.BeEmpty())
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("result=closed"))
	})

	ginkgo.It("passes a busy-target refusal through verbatim", func() {
		cli.fields["running"] = "false"
		liveness.actual = RowActualLive
		closer.token = "refused:busy-target"
		closer.detail = "wrapper child sid-1 is working with 1 pending turn(s), not idle"

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Result).To(gomega.Equal("refused:busy-target"))
		gomega.Expect(result.Detail).To(gomega.ContainSubstring("pending turn"))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("result=refused:busy-target"))
	})

	ginkgo.It("does nothing when wanted and actual already agree", func() {
		liveness.actual = RowActualLive

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Action).To(gomega.Equal("none"))
		gomega.Expect(result.Result).To(gomega.Equal(ReconcileResultNoop))
		gomega.Expect(result.Detail).To(gomega.ContainSubstring("already live"))
		gomega.Expect(opener.rows).To(gomega.BeEmpty())
		gomega.Expect(closer.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("does nothing for a page with no running key", func() {
		delete(cli.fields, "running")

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Action).To(gomega.Equal("none"))
		gomega.Expect(result.Detail).To(gomega.ContainSubstring("no running key"))
		gomega.Expect(opener.rows).To(gomega.BeEmpty())
		gomega.Expect(closer.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("leaves a row alone when the actual state is unknown", func() {
		liveness.actual = RowActualUnknown

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Action).To(gomega.Equal("none"))
		gomega.Expect(result.Detail).To(gomega.ContainSubstring("unknown"))
		gomega.Expect(opener.rows).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses liveness-unreadable when the actual state cannot be measured", func() {
		liveness.err = errors.New("registry unreadable")

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Result).To(gomega.Equal(ReconcileRefusedLivenessUnreadable))
		gomega.Expect(opener.rows).To(gomega.BeEmpty())
		gomega.Expect(closer.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses page-unreadable for a missing page", func() {
		cli.err = errors.New("find task: file not found")

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Result).To(gomega.Equal(ReconcileRefusedPageUnreadable))
		gomega.Expect(opener.rows).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses a row from another vault family", func() {
		surface.OwnVault = DaemonVault{Name: "seibert-brogrammers"}

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Result).To(gomega.Equal(ReconcileRefusedVaultMismatch))
		gomega.Expect(opener.rows).To(gomega.BeEmpty())
		gomega.Expect(closer.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("closes a live session on a held row", func() {
		cli.fields["status"] = "hold"
		liveness.actual = RowActualLive

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Action).To(gomega.Equal("close"))
		gomega.Expect(result.Result).To(gomega.Equal(ReconcileResultClosed))
		gomega.Expect(closer.calls).To(gomega.Equal([]string{"task:sid-1"}))
	})

	ginkgo.It("closes a live session on a row deferred beyond the floor", func() {
		cli.fields["defer_date"] = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC).Format(time.RFC3339)
		liveness.actual = RowActualLive

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Action).To(gomega.Equal("close"))
		gomega.Expect(closer.calls).To(gomega.Equal([]string{"task:sid-1"}))
	})

	ginkgo.It("does not open a deferred row", func() {
		cli.fields["defer_date"] = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC).Format(time.RFC3339)
		liveness.actual = RowActualAbsent

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Action).To(gomega.Equal("none"))
		gomega.Expect(opener.rows).To(gomega.BeEmpty())
	})

	ginkgo.It("passes an open refusal through verbatim", func() {
		opener.verdicts = []OpenVerdict{{
			Kind: "task", Vault: "private-personal", Name: "T",
			Branch: OpenBranchRefused, Reason: OpenReasonParked,
			Message: `"T" is parked: sleeping 2026-12-22T00:00:00Z`,
		}}

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Action).To(gomega.Equal("open"))
		gomega.Expect(result.Result).To(gomega.Equal("refused:" + OpenReasonParked))
		gomega.Expect(result.Detail).To(gomega.ContainSubstring("parked"))
	})

	ginkgo.It("answers a malformed body with ErrInvalidReconcileRequest", func() {
		_, err := surface.Serve(ctx, []byte(`nope`))
		gomega.Expect(errors.Is(err, ErrInvalidReconcileRequest)).To(gomega.BeTrue())
	})

	ginkgo.It("answers an unknown kind with ErrInvalidReconcileRequest", func() {
		_, err := surface.Serve(ctx, []byte(`{"vault":"v","kind":"theme","name":"T"}`))
		gomega.Expect(errors.Is(err, ErrInvalidReconcileRequest)).To(gomega.BeTrue())
	})

	ginkgo.It("answers an empty name with ErrInvalidReconcileRequest", func() {
		_, err := surface.Serve(ctx, []byte(`{"vault":"v","kind":"task","name":" "}`))
		gomega.Expect(errors.Is(err, ErrInvalidReconcileRequest)).To(gomega.BeTrue())
	})
})
