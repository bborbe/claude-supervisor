// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

// countingLaunchInspector records every batch call and the ids it was asked.
type countingLaunchInspector struct {
	states map[string]pkg.LaunchState
	calls  [][]string
}

func (c *countingLaunchInspector) LaunchStates(
	_ context.Context, ids []string,
) map[string]pkg.LaunchState {
	c.calls = append(c.calls, append([]string(nil), ids...))
	out := make(map[string]pkg.LaunchState, len(ids))
	for _, id := range ids {
		out[id] = c.states[id]
	}
	return out
}

var _ = ginkgo.Describe("resumeEvidenceCache launch states", func() {
	ctx := context.Background()

	ginkgo.It("keeps the cache ttl in the 10-15 second window", func() {
		gomega.Expect(resumeEvidenceCacheTTL).To(gomega.BeNumerically(">=", 10*time.Second))
		gomega.Expect(resumeEvidenceCacheTTL).To(gomega.BeNumerically("<=", 15*time.Second))
	})

	ginkgo.It("reuses an answer within the ttl, asks only for missing ids, and re-asks after it", func() {
		now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
		cache := &resumeEvidenceCache{ttl: resumeEvidenceCacheTTL, now: func() time.Time { return now }}
		inspector := &countingLaunchInspector{states: map[string]pkg.LaunchState{
			"a": pkg.LaunchStateHeld,
			"b": pkg.LaunchStateStarting,
		}}

		first := cache.launchStates(ctx, []string{"a"}, inspector)
		gomega.Expect(first["a"]).To(gomega.Equal(pkg.LaunchStateHeld))
		gomega.Expect(inspector.calls).To(gomega.Equal([][]string{{"a"}}))

		now = now.Add(5 * time.Second)
		second := cache.launchStates(ctx, []string{"a", "b"}, inspector)
		gomega.Expect(second["a"]).To(gomega.Equal(pkg.LaunchStateHeld))
		gomega.Expect(second["b"]).To(gomega.Equal(pkg.LaunchStateStarting))
		gomega.Expect(inspector.calls).To(gomega.Equal([][]string{{"a"}, {"b"}}),
			"the cached id is not asked again; only the missing id is")

		now = now.Add(10 * time.Second)
		third := cache.launchStates(ctx, []string{"a"}, inspector)
		gomega.Expect(third["a"]).To(gomega.Equal(pkg.LaunchStateHeld))
		gomega.Expect(inspector.calls).To(gomega.Equal([][]string{{"a"}, {"b"}, {"a"}}),
			"an expired id is asked again")
	})

	ginkgo.It("never caches an unknown state, so the next request retries", func() {
		now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
		cache := &resumeEvidenceCache{ttl: resumeEvidenceCacheTTL, now: func() time.Time { return now }}
		inspector := &countingLaunchInspector{states: map[string]pkg.LaunchState{
			"x": pkg.LaunchStateUnknown,
		}}

		gomega.Expect(cache.launchStates(ctx, []string{"x"}, inspector)["x"]).
			To(gomega.Equal(pkg.LaunchStateUnknown))
		gomega.Expect(cache.launchStates(ctx, []string{"x"}, inspector)["x"]).
			To(gomega.Equal(pkg.LaunchStateUnknown))
		gomega.Expect(inspector.calls).To(gomega.HaveLen(2))
		gomega.Expect(cache.launchByID).To(gomega.BeEmpty())
	})

	ginkgo.It("prunes expired entries so the map stays bounded", func() {
		now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
		cache := &resumeEvidenceCache{ttl: resumeEvidenceCacheTTL, now: func() time.Time { return now }}
		inspector := &countingLaunchInspector{states: map[string]pkg.LaunchState{
			"old": pkg.LaunchStateIdle,
			"new": pkg.LaunchStateIdle,
		}}

		cache.launchStates(ctx, []string{"old"}, inspector)
		now = now.Add(6 * time.Second)
		cache.launchStates(ctx, []string{"new"}, inspector)
		now = now.Add(7 * time.Second)
		cache.launchStates(ctx, []string{"new"}, inspector)

		gomega.Expect(cache.launchByID).NotTo(gomega.HaveKey("old"))
		gomega.Expect(cache.launchByID).To(gomega.HaveKey("new"))
	})
})
