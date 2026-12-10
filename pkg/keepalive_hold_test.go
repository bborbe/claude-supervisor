// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/sessionholds"
)

var _ = ginkgo.Describe("NewKeepaliveHold", func() {
	ctx := context.Background()

	const held = "aaaaaaaa-1111-2222-3333-444444444444"

	deps := func(dir string) sessionholds.Deps {
		return sessionholds.Deps{
			StorePath:   filepath.Join(dir, "session-holds.json"),
			LockPath:    filepath.Join(dir, "session-holds.json.lock"),
			RegistryDir: filepath.Join(dir, "sessions"),
			RoleMapPath: filepath.Join(dir, "role-map.json"),
			Panes:       func(context.Context) ([]sessionholds.Pane, error) { return []sessionholds.Pane{}, nil },
		}
	}

	seed := func(dir string, entries map[string]string) {
		document := map[string]any{"version": 1, "holds": map[string]any{}}
		holds := document["holds"].(map[string]any)
		for sid, reason := range entries {
			holds[sid] = map[string]any{"reason": reason, "held_at": "2026-12-01T00:00:00Z", "held_by": "operator"}
		}
		raw, err := json.Marshal(document)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "session-holds.json"), raw, 0o600)).To(gomega.Succeed())
	}

	ginkgo.It("reports HoldHeld for a store entry", func() {
		dir := ginkgo.GinkgoT().TempDir()
		seed(dir, map[string]string{held: "operator: leave it"})
		state, err := NewKeepaliveHold(deps(dir))(ctx, held)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(state).To(gomega.Equal(HoldHeld))
	})

	ginkgo.It("reports HoldNotHeld for a clean session", func() {
		dir := ginkgo.GinkgoT().TempDir()
		seed(dir, map[string]string{})
		state, err := NewKeepaliveHold(deps(dir))(ctx, held)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(state).To(gomega.Equal(HoldNotHeld))
	})

	// ⚠️ The load-bearing case: an UNREADABLE pane list is HoldUnknown, DISTINCT
	// from HoldHeld, so the tick reports `reason=hold-unknown` not `reason=hold`.
	ginkgo.It("reports HoldUnknown when the pane list cannot be read and a Hold window is configured", func() {
		dir := ginkgo.GinkgoT().TempDir()
		seed(dir, map[string]string{})
		gomega.Expect(os.WriteFile(filepath.Join(dir, "role-map.json"),
			[]byte(`{"Hold": {"window_id": 11}}`), 0o600)).To(gomega.Succeed())
		broken := deps(dir)
		broken.Panes = func(context.Context) ([]sessionholds.Pane, error) {
			return nil, os.ErrDeadlineExceeded
		}
		state, err := NewKeepaliveHold(broken)(ctx, held)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(state).To(gomega.Equal(HoldUnknown))
		gomega.Expect(state).NotTo(gomega.Equal(HoldHeld))
	})

	ginkgo.It("refuses an empty session id", func() {
		dir := ginkgo.GinkgoT().TempDir()
		_, err := NewKeepaliveHold(deps(dir))(ctx, "")
		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})
