// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"context"
	stderrors "errors"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

// fakeVault is a VaultAPIClient over fixed rows and pages.
type fakeVault struct {
	rows  map[string][]pkg.VaultAPIRow
	pages map[string]pkg.VaultAPIPage
	err   error
}

func (f fakeVault) List(context.Context, string) ([]pkg.VaultAPIRow, error) {
	return nil, nil
}

func (f fakeVault) ListAll(_ context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.rows[kind], nil
}

func (f fakeVault) Page(_ context.Context, _, id string) (pkg.VaultAPIPage, error) {
	return f.pages[id], nil
}

var _ = ginkgo.Describe("the vault anchor", func() {
	ctx := context.Background()

	ginkgo.It("reports the sessions every page carries", func() {
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{rows: map[string][]pkg.VaultAPIRow{
			"task": {{ID: "t1", SessionID: "sid-1", Status: "in_progress"}},
		}}}
		carried, complete := anchor.Sessions(ctx)
		gomega.Expect(complete).To(gomega.BeTrue())
		gomega.Expect(carried).To(gomega.HaveKey("sid-1"))
	})

	// A failed read proved nothing — that is task-unresolved, not unanchored.
	ginkgo.It("reports incomplete when a kind cannot be read", func() {
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{err: stderrors.New("down")}}
		_, complete := anchor.Sessions(ctx)
		gomega.Expect(complete).To(gomega.BeFalse())
	})

	ginkgo.DescribeTable("terminal statuses permit the close",
		func(status string, wantOpen bool) {
			anchor := &managerfleet.VaultAnchor{Client: fakeVault{rows: map[string][]pkg.VaultAPIRow{
				"task": {{ID: "t1", SessionID: "sid-1", Status: status}},
			}}}
			gomega.Expect(anchor.Open(ctx, "sid-1")).To(gomega.Equal(wantOpen))
		},
		ginkgo.Entry("in_progress is open", "in_progress", true),
		ginkgo.Entry("completed is terminal", "completed", false),
		ginkgo.Entry("aborted is terminal", "aborted", false),
		// `hold` is the operator's own decision, not an absence of one.
		ginkgo.Entry("hold is terminal", "hold", false),
	)

	ginkgo.It("reports uncarded when a gate is declared with no card", func() {
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{
			rows: map[string][]pkg.VaultAPIRow{
				"task": {{ID: "t1", SessionID: "sid-1", Status: "in_progress"}},
			},
			pages: map[string]pkg.VaultAPIPage{
				"t1": {Body: "# Tasks\n\n- [ ] ⚠️ production-touching — restart the daemon\n"},
			},
		}}
		gomega.Expect(anchor.GateUncarded(ctx, "sid-1")).To(gomega.BeTrue())
	})

	ginkgo.It("does not report uncarded when the page records a card", func() {
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{
			rows: map[string][]pkg.VaultAPIRow{
				"task": {{ID: "t1", SessionID: "sid-1", Status: "in_progress"}},
			},
			pages: map[string]pkg.VaultAPIPage{
				"t1": {
					Frontmatter: map[string]any{"card_id": "0123456789abcdef0123456789abcdef"},
					Body:        "# Tasks\n\n- [ ] ⚠️ production-touching — restart the daemon\n",
				},
			},
		}}
		gomega.Expect(anchor.GateUncarded(ctx, "sid-1")).To(gomega.BeFalse())
	})

	ginkgo.It("does not report uncarded when no gate is declared", func() {
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{
			rows: map[string][]pkg.VaultAPIRow{
				"task": {{ID: "t1", SessionID: "sid-1", Status: "in_progress"}},
			},
			pages: map[string]pkg.VaultAPIPage{"t1": {Body: "# Tasks\n\n- [ ] write the test\n"}},
		}}
		gomega.Expect(anchor.GateUncarded(ctx, "sid-1")).To(gomega.BeFalse())
	})
})
