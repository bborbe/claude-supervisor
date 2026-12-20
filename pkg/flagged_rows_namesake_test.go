// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The Python classifier's stale-id namesake rule (`scripts/flagged-rows.py:1232-1233`):
// a row whose own session reads ABSENT or none is LIVE when a live session carries
// the row's page name. These specs drive the real VaultAPIFlaggedRowsSource, so the
// rule must live in indexVerdicts + rowForItem — a helper-only implementation fails.
var _ = ginkgo.Describe("namesake liveness promotion", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() { ctx = context.Background() })

	source := func(client VaultAPIClient, registry SessionRegistry) VaultAPIFlaggedRowsSource {
		return VaultAPIFlaggedRowsSource{
			Client:     client,
			Supervisor: nativeSupervisor{},
			Registry:   registry,
		}
	}

	liveNamed := func(name string) SessionRegistry {
		return &fakeFleetRegistry{entries: []RegistryEntry{
			{SessionID: "s-live", Name: name, PID: 1},
		}}
	}

	deadSessionTask := func(name string) fakeVaultAPI {
		row := taskRowWith("t1", name, map[string]any{
			"role": "agent", "flag_set_by": "operator",
		})
		row.SessionID = "s-dead"
		return fakeVaultAPI{eligible: map[string][]VaultAPIRow{"task": {row}}}
	}

	ginkgo.It("promotes a dead-session row to LIVE when a live session carries its name", func() {
		rows, err := source(deadSessionTask("Start Day"), liveNamed("Start Day")).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Liveness).To(gomega.Equal("LIVE"))
		gomega.Expect(rows[0].Branch).To(gomega.Equal("skip"))
	})

	ginkgo.It("matches a registry name after stripping the status glyph", func() {
		// The registry label carries the `⚙ ` prefix; the page name does not.
		rows, err := source(
			deadSessionTask("Alpha Task"), liveNamed(TabNameFor("Alpha Task")),
		).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Liveness).To(gomega.Equal("LIVE"))
	})

	ginkgo.It("matches a manager name form so a live goal manager covers the goal", func() {
		client := fakeVaultAPI{eligible: map[string][]VaultAPIRow{"goal": {{
			ID: "g1", Title: "A Goal", Status: "in_progress", Flag: true,
			Vault: "private-personal", FlagSetBy: "operator", Role: "manager",
		}}}}

		rows, err := source(client, liveNamed("A Goal Goal Manager")).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Liveness).To(gomega.Equal("LIVE"))
	})

	ginkgo.It("leaves a dead-session row ABSENT when no live session carries its name", func() {
		rows, err := source(deadSessionTask("Start Day"), liveNamed("Some Other Session")).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Liveness).To(gomega.Equal("ABSENT"))
		gomega.Expect(rows[0].Branch).To(gomega.Equal("resume"))
	})

	ginkgo.It("leaves a sessionless row none when no live session carries its name", func() {
		client := fakeVaultAPI{eligible: map[string][]VaultAPIRow{"task": {
			taskRowWith("t1", "Start Day", map[string]any{
				"role": "agent", "flag_set_by": "operator",
			}),
		}}}

		rows, err := source(client, liveNamed("Some Other Session")).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Liveness).To(gomega.Equal("none"))
		gomega.Expect(rows[0].Branch).To(gomega.Equal("create"))
	})

	ginkgo.It("does not promote a sessionless row when the registry read fails", func() {
		client := fakeVaultAPI{eligible: map[string][]VaultAPIRow{"task": {
			taskRowWith("t1", "Start Day", map[string]any{
				"role": "agent", "flag_set_by": "operator",
			}),
		}}}
		registry := &fakeFleetRegistry{err: stderrors.New("registry unreadable")}

		rows, err := source(client, registry).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Liveness).To(gomega.Equal("none"))
	})
})
