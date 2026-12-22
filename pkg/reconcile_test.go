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

// failingKeyVaultCLI fails the read of one frontmatter key and answers the rest.
type failingKeyVaultCLI struct {
	inner *reconcileFakeVaultCLI
	key   string
}

func (f failingKeyVaultCLI) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if len(args) > 0 && args[len(args)-1] == f.key {
		return nil, errors.New("vault-cli failed")
	}
	return f.inner.Run(ctx, name, args...)
}

// reconcileFakeLiveness answers one fixed actual state, or an error.
type reconcileFakeLiveness struct {
	actual     RowActual
	actualMode RowMode
	modeErr    error
	err        error
	calls      []string
	modeCalls  []string
}

func (l *reconcileFakeLiveness) Actual(
	_ context.Context, kind, name, sessionID string,
) (RowActual, error) {
	l.calls = append(l.calls, kind+":"+name+":"+sessionID)
	return l.actual, l.err
}

func (l *reconcileFakeLiveness) ActualMode(
	_ context.Context, kind, name, sessionID string,
) (RowMode, error) {
	l.modeCalls = append(l.modeCalls, kind+":"+name+":"+sessionID)
	return l.actualMode, l.modeErr
}

// reconcileFakeRestarter records every restart call and answers one fixed
// reply or error.
type reconcileFakeRestarter struct {
	calls []map[string]any
	reply string
	err   error
}

func (r *reconcileFakeRestarter) RestartSession(
	_ context.Context, args json.RawMessage,
) ([]byte, error) {
	var body map[string]any
	_ = json.Unmarshal(args, &body)
	r.calls = append(r.calls, body)
	if r.err != nil {
		return nil, r.err
	}
	return []byte(r.reply), nil
}

// reconcileFakeCloser records every close and answers one fixed token.
type reconcileFakeCloser struct {
	calls  []string
	forced []string
	token  string
	detail string
}

func (c *reconcileFakeCloser) CloseStopGuarded(
	_ context.Context, kind, sessionID string,
) (string, string) {
	c.calls = append(c.calls, kind+":"+sessionID)
	return c.token, c.detail
}

func (c *reconcileFakeCloser) CloseStopForced(
	_ context.Context, sessionID string,
) (string, string) {
	c.forced = append(c.forced, sessionID)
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
		ctx       context.Context
		cli       *reconcileFakeVaultCLI
		liveness  *reconcileFakeLiveness
		closer    *reconcileFakeCloser
		opener    *reconcileFakeOpen
		restarter *reconcileFakeRestarter
		lines     []string
		surface   *ReconcileSurface
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		cli = &reconcileFakeVaultCLI{fields: map[string]string{
			"status": "in_progress", "claude_session_id": "sid-1", "running": "true",
			"role": "agent", "mode": "headless", "flag": "false",
		}}
		liveness = &reconcileFakeLiveness{actual: RowActualAbsent, actualMode: RowModeHeadless}
		closer = &reconcileFakeCloser{token: "closed", detail: "closed"}
		opener = &reconcileFakeOpen{}
		restarter = &reconcileFakeRestarter{
			reply: `{"session_id":"sid-1","state":"starting","mode_source":"override"}`,
		}
		lines = nil
		surface = &ReconcileSurface{
			Vaults:    fixedVaultLister{vaults: []Vault{{Name: "private-personal", Path: "/vault"}}},
			OwnVault:  DaemonVault{Name: "private-personal"},
			Liveness:  liveness,
			Open:      opener,
			Closer:    closer,
			Restarter: restarter,
			VaultCLI:  cli,
			Now:       fixedNow(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)),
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
		gomega.Expect(opener.rows[0][0].Page).NotTo(gomega.BeNil(),
			"the open decision must read the page the surface read fresh, not the cached row")
		gomega.Expect(opener.rows[0][0].Page.Fields["running"]).To(gomega.Equal("true"))
		gomega.Expect(opener.rows[0][0].Page.Fields["role"]).To(gomega.Equal("agent"))
		gomega.Expect(opener.rows[0][0].Page.Fields["mode"]).To(gomega.Equal("headless"))
		gomega.Expect(opener.rows[0][0].Page.Fields["claude_session_id"]).To(gomega.Equal("sid-1"))
		gomega.Expect(closer.calls).To(gomega.BeEmpty())
		gomega.Expect(lines).To(gomega.HaveLen(1))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("job=reconcile"))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring(`name="T"`))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("result=opened"))
	})

	ginkgo.It("carries the fresh running=true page so a stale cached row cannot park the open", func() {
		// A stale vault-api row still says running: false; the surface read the
		// page through vault-cli and saw running: true. The open decision must
		// see the fresh page, or it would refuse `refused:parked` on the stale
		// `running: false`.
		surface.Pages = stalePages{}

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Result).To(gomega.Equal(ReconcileResultOpened))
		gomega.Expect(opener.rows).To(gomega.HaveLen(1))
		page := opener.rows[0][0].Page
		gomega.Expect(page).NotTo(gomega.BeNil())
		gomega.Expect(page.Fields["running"]).To(gomega.Equal("true"))
		gomega.Expect(page.Fields["status"]).To(gomega.Equal("in_progress"))
		gomega.Expect(page.Fields["defer_date"]).To(gomega.BeEmpty())
	})

	ginkgo.It("closes a stopped row with a live session through the close guards", func() {
		cli.fields["running"] = "false"
		liveness.actual = RowActualLive

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Action).To(gomega.Equal("close"))
		gomega.Expect(result.Result).To(gomega.Equal(ReconcileResultClosed))
		gomega.Expect(closer.calls).To(gomega.Equal([]string{"task:sid-1"}))
		gomega.Expect(closer.forced).To(gomega.BeEmpty())
		gomega.Expect(result.Forced).To(gomega.BeFalse())
		gomega.Expect(opener.rows).To(gomega.BeEmpty())
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("result=closed"))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("force=false"))
	})

	ginkgo.It("force-closes a stopped row with a live session when the request carries now", func() {
		cli.fields["running"] = "false"
		liveness.actual = RowActualLive

		result := serve(`{"vault":"private-personal","kind":"task","name":"T","now":true}`)

		gomega.Expect(result.Action).To(gomega.Equal("close"))
		gomega.Expect(result.Result).To(gomega.Equal(ReconcileResultClosed))
		gomega.Expect(result.Forced).To(gomega.BeTrue())
		gomega.Expect(closer.forced).To(gomega.Equal([]string{"sid-1"}))
		gomega.Expect(closer.calls).To(gomega.BeEmpty())
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("force=true"))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("result=closed"))
		gomega.Expect(lines[0]).NotTo(gomega.ContainSubstring("refused:busy-target"))
	})

	ginkgo.It("leaves a live operator-flagged row open although its page says running: false", func() {
		cli.fields["running"], cli.fields["flag"], cli.fields["flag_set_by"] = "false", "true", "operator"
		liveness.actual = RowActualLive

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Action).To(gomega.Equal("none"))
		gomega.Expect(result.Detail).To(gomega.ContainSubstring("operator's flag"))
		gomega.Expect(result.Running).To(gomega.BeFalse(), "running stays the page's own value")
		gomega.Expect(closer.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("closes a live agent-flagged row whose page says running: false", func() {
		cli.fields["running"], cli.fields["flag"], cli.fields["flag_set_by"] = "false", "true", "agent"
		liveness.actual = RowActualLive

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Action).To(gomega.Equal("close"))
		gomega.Expect(closer.calls).To(gomega.Equal([]string{"task:sid-1"}))
	})

	ginkgo.It("closes through the guards after unflag and stop", func() {
		cli.fields["running"], cli.fields["flag"] = "false", "false"
		liveness.actual = RowActualLive

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Action).To(gomega.Equal("close"))
		gomega.Expect(closer.calls).To(gomega.Equal([]string{"task:sid-1"}))
		gomega.Expect(closer.forced).To(gomega.BeEmpty())
	})

	ginkgo.DescribeTable("opens an absent operator-flagged row the park guard lets through",
		func(running string) {
			cli.fields["running"], cli.fields["flag"], cli.fields["flag_set_by"] = running, "true", "legacy"

			result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

			gomega.Expect(result.Action).To(gomega.Equal("open"))
			gomega.Expect(opener.rows).To(gomega.HaveLen(1))
			row := opener.rows[0][0]
			park, err := NewSweepGateParkReader(
				ginkgo.GinkgoT().TempDir(), surface.Now,
			).Park(ctx, row, *row.Page)
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(park.Kind).To(gomega.BeEmpty())
		},
		ginkgo.Entry("no running key", ""),
		ginkgo.Entry("running: false", "false"),
	)

	ginkgo.It("force-closes a live operator-flagged row after the card wrote running: false", func() {
		cli.fields["running"], cli.fields["flag"], cli.fields["flag_set_by"] = "false", "true", "operator"
		liveness.actual = RowActualLive

		result := serve(`{"vault":"private-personal","kind":"task","name":"T","now":true}`)

		gomega.Expect(result.Action).To(gomega.Equal("close"))
		gomega.Expect(closer.forced).To(gomega.Equal([]string{"sid-1"}))
		gomega.Expect(closer.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("does not open an absent operator-flagged row on a now request", func() {
		cli.fields["running"], cli.fields["flag"], cli.fields["flag_set_by"] = "false", "true", "operator"

		result := serve(`{"vault":"private-personal","kind":"task","name":"T","now":true}`)

		gomega.Expect(result.Action).To(gomega.Equal("none"))
		gomega.Expect(opener.rows).To(gomega.BeEmpty())
	})

	ginkgo.DescribeTable("a finished operator-flagged row",
		func(status, running string, actual RowActual, wantAction string) {
			cli.fields["status"], cli.fields["running"] = status, running
			cli.fields["flag"], cli.fields["flag_set_by"] = "true", "operator"
			liveness.actual = actual

			result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

			gomega.Expect(result.Action).To(gomega.Equal(wantAction))
			gomega.Expect(opener.rows).To(gomega.BeEmpty())
			gomega.Expect(len(closer.calls) == 1).To(gomega.Equal(wantAction == "close"))
		},
		ginkgo.Entry("completed is not opened", "completed", "", RowActualAbsent, "none"),
		ginkgo.Entry("aborted is not opened", "aborted", "false", RowActualAbsent, "none"),
		ginkgo.Entry("completed with a stale running: true is not opened", "completed", "true", RowActualAbsent, "none"),
		ginkgo.Entry("completed with running: false closes its live session", "completed", "false", RowActualLive, "close"),
	)

	ginkgo.It("closes nothing when the flag cannot be read", func() {
		cli.fields["running"] = "false"
		liveness.actual = RowActualLive
		surface.VaultCLI = failingKeyVaultCLI{inner: cli, key: "flag_set_by"}

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Result).To(gomega.Equal(ReconcileRefusedPageUnreadable))
		gomega.Expect(closer.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("does not close a running row on a now request", func() {
		liveness.actual = RowActualLive

		result := serve(`{"vault":"private-personal","kind":"task","name":"T","now":true}`)

		gomega.Expect(result.Action).To(gomega.Equal("none"))
		gomega.Expect(closer.forced).To(gomega.BeEmpty())
		gomega.Expect(closer.calls).To(gomega.BeEmpty())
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

	ginkgo.It("switches a live headless session to interactive when the page wants interactive", func() {
		cli.fields["mode"] = "interactive"
		liveness.actual = RowActualLive
		liveness.actualMode = RowModeHeadless

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Action).To(gomega.Equal("switch"))
		gomega.Expect(result.Result).To(gomega.Equal(ReconcileResultSwitched))
		gomega.Expect(result.Mode).To(gomega.Equal("interactive"))
		gomega.Expect(result.ActualMode).To(gomega.Equal("headless"))
		gomega.Expect(restarter.calls).To(gomega.HaveLen(1))
		gomega.Expect(restarter.calls[0]["session_id"]).To(gomega.Equal("sid-1"))
		gomega.Expect(restarter.calls[0]["mode"]).To(gomega.Equal("interactive"))
		gomega.Expect(restarter.calls[0]["reason"]).To(gomega.Equal("mode-switch"))
		gomega.Expect(restarter.calls[0]["prompt"]).To(gomega.Equal(""))
		gomega.Expect(closer.calls).To(gomega.BeEmpty())
		gomega.Expect(opener.rows).To(gomega.BeEmpty())
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("decision=switch"))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("result=switched"))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("mode=interactive"))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("actual_mode=headless"))
	})

	ginkgo.It("switches a live interactive session to headless when the page wants headless", func() {
		cli.fields["mode"] = "headless"
		liveness.actual = RowActualLive
		liveness.actualMode = RowModeInteractive

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Action).To(gomega.Equal("switch"))
		gomega.Expect(result.Result).To(gomega.Equal(ReconcileResultSwitched))
		gomega.Expect(restarter.calls).To(gomega.HaveLen(1))
		gomega.Expect(restarter.calls[0]["mode"]).To(gomega.Equal("headless"))
		gomega.Expect(restarter.calls[0]["session_id"]).To(gomega.Equal("sid-1"))
		gomega.Expect(restarter.calls[0]["prompt"]).To(gomega.Equal(`/vault-cli:work-on-task "T"`))
	})

	ginkgo.It("passes a busy-target refusal through verbatim when the switch is refused", func() {
		cli.fields["mode"] = "interactive"
		liveness.actual = RowActualLive
		liveness.actualMode = RowModeHeadless
		restarter.err = errors.New(
			"busy-target: session sid-1 — the target is mid-turn (status busy)",
		)

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Action).To(gomega.Equal("switch"))
		gomega.Expect(result.Result).To(gomega.Equal("refused:busy-target"))
		gomega.Expect(result.Detail).To(gomega.ContainSubstring("mid-turn"))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("result=refused:busy-target"))
	})

	ginkgo.It("does not switch when the live session already runs in the wanted mode", func() {
		cli.fields["mode"] = "headless"
		liveness.actual = RowActualLive
		liveness.actualMode = RowModeHeadless

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Action).To(gomega.Equal("none"))
		gomega.Expect(result.Result).To(gomega.Equal(ReconcileResultNoop))
		gomega.Expect(result.Detail).To(gomega.ContainSubstring("already live"))
		gomega.Expect(restarter.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("leaves a live row alone when the live session's mode is unknown", func() {
		cli.fields["mode"] = "interactive"
		liveness.actual = RowActualLive
		liveness.actualMode = RowModeUnknown

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Action).To(gomega.Equal("none"))
		gomega.Expect(result.Result).To(gomega.Equal(ReconcileResultNoop))
		gomega.Expect(result.Detail).To(gomega.ContainSubstring("mode unknown"))
		gomega.Expect(restarter.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses the switch when no restarter is configured", func() {
		surface.Restarter = nil
		cli.fields["mode"] = "interactive"
		liveness.actual = RowActualLive
		liveness.actualMode = RowModeHeadless

		result := serve(`{"vault":"private-personal","kind":"task","name":"T"}`)

		gomega.Expect(result.Action).To(gomega.Equal("switch"))
		gomega.Expect(result.Result).To(gomega.Equal("refused:restarter-unrunnable"))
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

// stalePages serves a cached row that still carries running: false, the shape a
// vault-api read cache shows right after the card's queued `running: true` write.
type stalePages struct{}

func (stalePages) ListVault(_ context.Context, _, _ string) ([]VaultAPIRow, error) {
	return []VaultAPIRow{{
		Title: "T", Vault: "private-personal", Status: "in_progress",
		SessionID: "sid-1", Running: false, RunningSet: true,
		Role: "agent", Mode: "headless", Path: "25 Tasks/T.md",
	}}, nil
}

func (stalePages) Page(context.Context, string, string, string) (VaultAPIPage, error) {
	return VaultAPIPage{}, nil
}
