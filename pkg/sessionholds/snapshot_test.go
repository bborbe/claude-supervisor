// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionholds

import (
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("Snapshot", func() {
	snapshotDeps := func(root string, panesCalls, registryCalls *int) Deps {
		store := filepath.Join(root, "session-holds.json")
		roleMap := filepath.Join(root, "role-map.json")
		gomega.Expect(os.WriteFile(store, []byte(
			`{"version":1,"holds":{"held-1":{"reason":"parked","held_at":"2026-12-21T10:00:00Z","held_by":"t"}}}`,
		), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(roleMap, []byte(`{"Hold":{"window_id":2}}`), 0o600)).
			To(gomega.Succeed())
		window := 2
		return Deps{
			StorePath:   store,
			LockPath:    store + ".lock",
			RoleMapPath: roleMap,
			RegistryDir: filepath.Join(root, "sessions"),
			Environ:     func(string) string { return "" },
			Panes: func(context.Context) ([]Pane, error) {
				*panesCalls++
				return []Pane{{PaneID: "7", WindowID: &window, Title: "pane-in-hold"}}, nil
			},
			RegistryNames: func(context.Context) (map[string]string, error) {
				*registryCalls++
				return map[string]string{"pane-in-hold": "in-window"}, nil
			},
		}
	}

	ginkgo.It("reads the role map, pane list and registry names once for many targets", func() {
		panesCalls, registryCalls := 0, 0
		deps := snapshotDeps(ginkgo.GinkgoT().TempDir(), &panesCalls, &registryCalls)
		snapshot := NewSnapshot(deps)

		verdict, reason := snapshot.State(context.Background(), "held-1")
		gomega.Expect(verdict).To(gomega.Equal(Held))
		gomega.Expect(reason).To(gomega.Equal("parked"))
		for _, target := range []string{"in-window", "other-1", "other-2", "other-3"} {
			got, _ := snapshot.State(context.Background(), target)
			if target == "in-window" {
				gomega.Expect(got).To(gomega.Equal(Held))
			} else {
				gomega.Expect(got).To(gomega.Equal(NotHeld))
			}
		}

		gomega.Expect(panesCalls).To(gomega.Equal(1))
		gomega.Expect(registryCalls).To(gomega.Equal(1))
	})

	ginkgo.It("answers the same verdict as State for every target", func() {
		panesCalls, registryCalls := 0, 0
		deps := snapshotDeps(ginkgo.GinkgoT().TempDir(), &panesCalls, &registryCalls)
		snapshot := NewSnapshot(deps)
		for _, target := range []string{"held-1", "in-window", "absent"} {
			want, wantReason := State(context.Background(), deps, target)
			got, gotReason := snapshot.State(context.Background(), target)
			gomega.Expect(got).To(gomega.Equal(want))
			gomega.Expect(gotReason).To(gomega.Equal(wantReason))
		}
	})

	ginkgo.It("maps a session to its pane once and strips the glyph from the title", func() {
		window := 2
		panesCalls := 0
		deps := Deps{
			StorePath:   filepath.Join(ginkgo.GinkgoT().TempDir(), "holds.json"),
			RoleMapPath: filepath.Join(ginkgo.GinkgoT().TempDir(), "role-map.json"),
			Panes: func(context.Context) ([]Pane, error) {
				panesCalls++
				return []Pane{
					{PaneID: "7", WindowID: &window, Title: "✳ pane-in-hold"},
					{PaneID: "8", WindowID: &window, Title: "✳ pane-in-hold"},
				}, nil
			},
			RegistryNames: func(context.Context) (map[string]string, error) {
				return map[string]string{"pane-in-hold": "in-window"}, nil
			},
		}
		gomega.Expect(os.WriteFile(deps.RoleMapPath, []byte(`{"Hold":{"window_id":2}}`), 0o600)).
			To(gomega.Succeed())
		snapshot := NewSnapshot(deps)

		for i := 0; i < 3; i++ {
			verdict, _ := snapshot.State(context.Background(), "in-window")
			gomega.Expect(verdict).To(gomega.Equal(Held))
		}
		// The first pane naming the session wins, as the scan did.
		gomega.Expect(snapshot.paneBySession["in-window"]).To(gomega.Equal("7"))
		gomega.Expect(panesCalls).To(gomega.Equal(1))
	})
})
