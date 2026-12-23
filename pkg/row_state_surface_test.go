// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"errors"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("RowStateSurface", func() {
	var (
		ctx         context.Context
		rows        *fakeRowStateRowsSource
		registry    *fakeFleetRegistry
		children    []Session
		childrenErr error
		launch      func(context.Context, string) LaunchState
		joiner      *fakeJoiner
		surface     *RowStateSurface
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		rows = &fakeRowStateRowsSource{rows: map[string][]VaultAPIRow{
			"task|private-personal": {{
				Title: "T", Status: "in_progress", SessionID: "s1",
				Running: true, RunningSet: true,
			}},
		}}
		registry = &fakeFleetRegistry{}
		children = nil
		childrenErr = nil
		launch = nil
		joiner = &fakeJoiner{panes: map[int]string{}}
		surface = &RowStateSurface{
			Vaults:   fixedVaultLister{vaults: []Vault{{Name: "private-personal", Path: "/vault"}}},
			OwnVault: DaemonVault{Name: "private-personal"},
			Rows:     rows,
			Registry: registry,
			Children: func(context.Context) ([]Session, error) {
				return children, childrenErr
			},
			Heartbeats:  func(context.Context) ([]HeartbeatRow, error) { return nil, nil },
			LaunchState: launch,
			Joiner:      joiner,
			Now:         fixedNow(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)),
		}
	})

	row := func() *VaultAPIRow {
		return &rows.rows["task|private-personal"][0]
	}

	serve := func() RowStateResult {
		result, err := surface.Serve(ctx, RowStateRequest{
			Vault: "private-personal", Kind: "task", Name: "T",
		})
		gomega.Expect(err).To(gomega.BeNil())
		return result
	}

	ginkgo.It("reports no session when the page records no session id", func() {
		row().SessionID = ""

		result := serve()

		gomega.Expect(result.State).To(gomega.Equal(RowSessionStateNoSession))
		gomega.Expect(result.SessionType).To(gomega.BeEmpty())
		gomega.Expect(result.Pane).To(gomega.BeEmpty())
	})

	ginkgo.It("reports live with the headless type for a wrapper child", func() {
		children = []Session{{ID: "s1", State: StateIdle, Mode: string(RowSessionTypeHeadless)}}

		result := serve()

		gomega.Expect(result.State).To(gomega.Equal(RowSessionStateLive))
		gomega.Expect(result.SessionType).To(gomega.Equal(RowSessionTypeHeadless))
		gomega.Expect(result.Pane).To(gomega.BeEmpty())
	})

	ginkgo.It("reports live with the interactive type and pane for a registry tab", func() {
		registry.entries = []RegistryEntry{{SessionID: "s1", PID: 42, Entrypoint: "cli"}}
		joiner.panes = map[int]string{42: "7"}

		result := serve()

		gomega.Expect(result.State).To(gomega.Equal(RowSessionStateLive))
		gomega.Expect(result.SessionType).To(gomega.Equal(RowSessionTypeInteractive))
		gomega.Expect(result.Pane).To(gomega.Equal("7"))
	})

	ginkgo.It("reports closing when the page wants a live session closed", func() {
		row().Running = false
		children = []Session{{ID: "s1", State: StateIdle, Mode: string(RowSessionTypeHeadless)}}

		result := serve()

		gomega.Expect(result.State).To(gomega.Equal(RowSessionStateClosing))
		gomega.Expect(result.SessionType).To(gomega.Equal(RowSessionTypeHeadless))
	})

	ginkgo.It("reports live for an operator-flagged row whose page says running: false", func() {
		row().Running, row().RunningSet, row().Flag, row().FlagSetBy = false, true, true, "operator"
		children = []Session{{ID: "s1", State: StateIdle, Mode: string(RowSessionTypeHeadless)}}

		gomega.Expect(serve().State).To(gomega.Equal(RowSessionStateLive))
	})

	ginkgo.It("reports starting for a child row that is still starting", func() {
		children = []Session{{ID: "s1", State: StateStarting, Mode: string(RowSessionTypeHeadless)}}

		result := serve()

		gomega.Expect(result.State).To(gomega.Equal(RowSessionStateStarting))
		gomega.Expect(result.SessionType).To(gomega.Equal(RowSessionTypeHeadless))
	})

	ginkgo.It("reports starting when a launch is in flight", func() {
		row().Mode = string(RowSessionTypeHeadless)
		surface.LaunchState = func(context.Context, string) LaunchState {
			return LaunchStateStarting
		}

		result := serve()

		gomega.Expect(result.State).To(gomega.Equal(RowSessionStateStarting))
		gomega.Expect(result.SessionType).To(gomega.Equal(RowSessionTypeHeadless))
	})

	ginkgo.It("reports unknown for a session with no claude-wrapper record", func() {
		result := serve()

		gomega.Expect(result.State).To(gomega.Equal(RowSessionStateUnknown))
		gomega.Expect(result.SessionType).To(gomega.BeEmpty())
	})

	ginkgo.It("reports unknown when the registry cannot be read", func() {
		registry.err = errors.New("registry boom")

		result := serve()

		gomega.Expect(result.State).To(gomega.Equal(RowSessionStateUnknown))
		gomega.Expect(result.Detail).To(gomega.ContainSubstring("registry"))
	})

	ginkgo.It("reports no session for a recorded session that ended", func() {
		children = []Session{{ID: "s1", State: StateExited, Mode: string(RowSessionTypeHeadless)}}

		result := serve()

		gomega.Expect(result.State).To(gomega.Equal(RowSessionStateNoSession))
	})

	ginkgo.It("reports unknown when the row list cannot be read", func() {
		rows.err = errors.New("vault-api failed")

		result := serve()

		gomega.Expect(result.State).To(gomega.Equal(RowSessionStateUnknown))
		gomega.Expect(result.Detail).To(gomega.ContainSubstring("vault-api failed"))
	})

	ginkgo.It("reports unknown when the page is absent from the vault list", func() {
		rows.rows["task|private-personal"] = nil

		result := serve()

		gomega.Expect(result.State).To(gomega.Equal(RowSessionStateUnknown))
		gomega.Expect(result.Detail).To(gomega.ContainSubstring("not found"))
	})

	ginkgo.It("reports unknown for an unconfigured vault", func() {
		result, err := surface.Serve(ctx, RowStateRequest{
			Vault: "other", Kind: "task", Name: "T",
		})

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(result.State).To(gomega.Equal(RowSessionStateUnknown))
		gomega.Expect(result.Detail).To(gomega.ContainSubstring("not configured"))
	})

	ginkgo.It("reports closing for a held row with a live session", func() {
		row().Status = "hold"
		children = []Session{{ID: "s1", State: StateIdle, Mode: string(RowSessionTypeHeadless)}}

		result := serve()

		gomega.Expect(result.State).To(gomega.Equal(RowSessionStateClosing))
	})

	ginkgo.It("refuses a malformed request", func() {
		_, err := surface.Serve(ctx, RowStateRequest{
			Vault: "private-personal", Kind: "widget", Name: "T",
		})

		gomega.Expect(errors.Is(err, ErrInvalidRowStateRequest)).To(gomega.BeTrue())
	})

	ginkgo.It("still reports live when the heartbeat read fails", func() {
		children = []Session{{ID: "s1", State: StateIdle, Mode: string(RowSessionTypeHeadless)}}
		surface.Heartbeats = func(context.Context) ([]HeartbeatRow, error) {
			return nil, errors.New("store down")
		}

		result := serve()

		gomega.Expect(result.State).To(gomega.Equal(RowSessionStateLive))
	})

	ginkgo.It("reports closing for a row deferred beyond the auto-close floor", func() {
		row().DeferDate = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC).Format(time.RFC3339)
		children = []Session{{ID: "s1", State: StateIdle, Mode: string(RowSessionTypeHeadless)}}

		result := serve()

		gomega.Expect(result.State).To(gomega.Equal(RowSessionStateClosing))
	})
})
