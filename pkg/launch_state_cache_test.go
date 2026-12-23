// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/sessionholds"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fakeLaunchSupervisor is the narrow supervisor half the cache talks to: the
// in-flight starting check plus a hold lookup from the caller's snapshot.
type fakeLaunchSupervisor struct {
	starting map[string]bool
}

func (f *fakeLaunchSupervisor) LaunchStateWith(
	ctx context.Context, id string, hold ResumeHold,
) LaunchState {
	if f.starting[id] {
		return LaunchStateStarting
	}
	state, _ := hold(ctx, id)
	return launchStateOf(state)
}

var _ = ginkgo.Describe("CachedLaunchState", func() {
	ginkgo.It("reuses one sessionholds snapshot within the TTL and reloads after it", func() {
		dir := ginkgo.GinkgoT().TempDir()
		roleMap := filepath.Join(dir, "role-map.json")
		gomega.Expect(os.WriteFile(roleMap, []byte(`{"Hold":{"window_id":1}}`), 0o644)).To(gomega.Succeed())
		paneCalls := 0
		deps := sessionholds.Deps{
			StorePath:   filepath.Join(dir, "holds.json"),
			RoleMapPath: roleMap,
			Panes: func(context.Context) ([]sessionholds.Pane, error) {
				paneCalls++
				return nil, nil
			},
			RegistryNames: func(context.Context) (map[string]string, error) {
				return map[string]string{}, nil
			},
		}
		now := time.Unix(1_700_000_000, 0)
		cache := NewCachedLaunchState(
			&fakeLaunchSupervisor{starting: map[string]bool{"starting-id": true}},
			deps, 2*time.Second, func() time.Time { return now },
		)

		gomega.Expect(cache.LaunchState(context.Background(), "starting-id")).
			To(gomega.Equal(LaunchStateStarting))
		gomega.Expect(paneCalls).To(gomega.Equal(0))

		gomega.Expect(cache.LaunchState(context.Background(), "s1")).
			To(gomega.Equal(LaunchStateIdle))
		gomega.Expect(cache.LaunchState(context.Background(), "s2")).
			To(gomega.Equal(LaunchStateIdle))
		gomega.Expect(paneCalls).To(gomega.Equal(1))

		now = now.Add(3 * time.Second)
		gomega.Expect(cache.LaunchState(context.Background(), "s3")).
			To(gomega.Equal(LaunchStateIdle))
		gomega.Expect(paneCalls).To(gomega.Equal(2))
	})
})
