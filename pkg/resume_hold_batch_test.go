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

var _ = ginkgo.Describe("NewResumeHoldBatch", func() {
	ctx := context.Background()

	const held = "aaaaaaaa-1111-2222-3333-444444444444"
	const free = "bbbbbbbb-1111-2222-3333-444444444444"

	deps := func(dir string, registryCalls *int) sessionholds.Deps {
		return sessionholds.Deps{
			StorePath:   filepath.Join(dir, "session-holds.json"),
			LockPath:    filepath.Join(dir, "session-holds.json.lock"),
			RegistryDir: filepath.Join(dir, "sessions"),
			RoleMapPath: filepath.Join(dir, "role-map.json"),
			Panes: func(context.Context) ([]sessionholds.Pane, error) {
				return []sessionholds.Pane{}, nil
			},
			RegistryNames: func(context.Context) (map[string]string, error) {
				*registryCalls++
				return map[string]string{}, nil
			},
		}
	}

	seed := func(dir string) {
		raw, err := json.Marshal(map[string]any{
			"version": 1,
			"holds": map[string]any{
				held: map[string]any{
					"reason":  "operator hand-resume",
					"held_at": "2026-12-01T00:00:00Z",
					"held_by": "operator",
				},
			},
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "session-holds.json"), raw, 0o600)).
			To(gomega.Succeed())
	}

	ginkgo.It("answers every id from one hold snapshot with the per-id verdicts", func() {
		dir := ginkgo.GinkgoT().TempDir()
		seed(dir)
		gomega.Expect(os.WriteFile(filepath.Join(dir, "role-map.json"),
			[]byte(`{"Hold": {"window_id": 11}}`), 0o600)).To(gomega.Succeed())
		registryCalls := 0

		states := NewResumeHoldBatch(deps(dir, &registryCalls))(
			ctx, []string{held, free, "cccccccc-1111-2222-3333-444444444444", ""},
		)

		gomega.Expect(states[held]).To(gomega.Equal(HoldHeld))
		gomega.Expect(states[free]).To(gomega.Equal(HoldNotHeld))
		gomega.Expect(states["cccccccc-1111-2222-3333-444444444444"]).To(gomega.Equal(HoldNotHeld))
		gomega.Expect(states[""]).To(gomega.Equal(HoldNotHeld))
		gomega.Expect(registryCalls).To(gomega.Equal(1), "one registry read answers every id")
	})
})
