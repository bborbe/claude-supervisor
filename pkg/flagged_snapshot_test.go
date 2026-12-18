// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"sync"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// countingVaultAPI wraps the fixture client and records every ListAll.
//
// The COUNT is the whole point: the row set the tick returns was correct before
// the snapshot existed and is correct after it, so only the number of list
// requests distinguishes the fix from the code it replaces. A test that asserted
// on rows alone would pass on the unfixed tree.
type countingVaultAPI struct {
	inner fakeVaultAPI
	mutex sync.Mutex
	all   map[string]int
}

func newCountingVaultAPI(inner fakeVaultAPI) *countingVaultAPI {
	return &countingVaultAPI{inner: inner, all: map[string]int{}}
}

func (c *countingVaultAPI) List(ctx context.Context, kind string) ([]VaultAPIRow, error) {
	return c.inner.List(ctx, kind)
}

func (c *countingVaultAPI) ListAll(ctx context.Context, kind string) ([]VaultAPIRow, error) {
	c.mutex.Lock()
	c.all[kind]++
	c.mutex.Unlock()
	return c.inner.ListAll(ctx, kind)
}

// ListFields counts as an unfiltered read. It is the same row SET as ListAll,
// only narrower, and the snapshot spec's claim is that the tick downloads each
// kind's whole row set ONCE — which is what this read is.
func (c *countingVaultAPI) ListFields(
	ctx context.Context, kind string, fields []string,
) ([]VaultAPIRow, error) {
	c.mutex.Lock()
	c.all[kind]++
	c.mutex.Unlock()
	return c.inner.ListFields(ctx, kind, fields)
}

// ListRunning is a FILTERED read and is not counted: the spec's claim is about how
// often the whole row set is downloaded, not about every request the tick makes.
func (c *countingVaultAPI) ListRunning(
	ctx context.Context, kind string,
) ([]VaultAPIRow, error) {
	return c.inner.ListRunning(ctx, kind)
}

func (c *countingVaultAPI) Page(
	ctx context.Context, kind, id, vault string,
) (VaultAPIPage, error) {
	return c.inner.Page(ctx, kind, id, vault)
}

// ListAllCount reports how many unfiltered lists this client served for one kind.
func (c *countingVaultAPI) ListAllCount(kind string) int {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return c.all[kind]
}

// ListAllCalls reports every unfiltered list this client served, the shape
// LoadDueParkIndex reads from a real client's transport counter.
func (c *countingVaultAPI) ListAllCalls() int64 {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	var total int64
	for _, count := range c.all {
		total += int64(count)
	}
	return total
}

// snapshotFixture is one flagged task plus a goal and a topic, so every kind the
// snapshot reads is exercised and a per-kind count is meaningful.
func snapshotFixture() fakeVaultAPI {
	return fakeVaultAPI{
		eligible: map[string][]VaultAPIRow{"task": {
			taskRowWith("t1", "Alpha", map[string]any{"role": "agent", "flag_set_by": "operator"}),
		}},
		all: map[string][]VaultAPIRow{
			"task":  {taskRowWith("t1", "Alpha", map[string]any{"role": "agent", "flag_set_by": "operator"})},
			"goal":  {{ID: "g1", Title: "Goal", Status: "in_progress", Vault: "private-personal"}},
			"topic": {{ID: "p1", Title: "Topic", Status: "in_progress", Vault: "private-personal"}},
		},
	}
}

// stubAutoCloser makes the close pass RUN, so the SC2 count covers all three
// readers. With AutoClose nil the pass returns before reading anything, and a
// regression that made the close pass list again would still measure 1.
type stubAutoCloser struct{}

func (stubAutoCloser) CloseGuarded(context.Context, string, string) (string, string) {
	return "closed", ""
}

func snapshotTick(client VaultAPIClient, clock libtime.CurrentDateTimeGetter) *FlaggedTick {
	return &FlaggedTick{
		Source: VaultAPIFlaggedRowsSource{
			Client:     client,
			Supervisor: nativeSupervisor{},
		},
		RowsSource: "vault-api",
		Reopener:   &recordingReopener{},
		Caps:       &recordingCaps{},
		AutoClose:  stubAutoCloser{},
		Now:        clock,
		Logf:       func(string, ...any) {},
		// A spec must never read the host's real child table: `Home` scopes the
		// state directory to an empty temp dir and `Getenv` answers nothing.
		Home:   ginkgo.GinkgoT().TempDir(),
		Getenv: func(string) string { return "" },
	}
}

// SC2: one tick issues exactly one ListAll per kind.
//
// Red at 5 on the code this replaces — Rows, ClosableRows and DeferredRows each
// ran their own ListAll per kind across the tick's three readers, so the vault was
// downloaded three times per tick and nine times over the three kinds. Red at 0 on
// a tick that never reads at all, which the exact-1 assertion catches where an
// "at most 1" would have passed it.
var _ = ginkgo.Describe("flagged tick: one download per kind per tick", func() {
	ginkgo.It("issues exactly one ListAll per kind for a full tick", func() {
		ctx := context.Background()
		client := newCountingVaultAPI(snapshotFixture())
		tick := snapshotTick(client, fixedNow(time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)))

		_, err := tick.Tick(ctx)
		gomega.Expect(err).To(gomega.BeNil())

		fmt.Printf("list_all task=%d goal=%d topic=%d\n",
			client.ListAllCount("task"), client.ListAllCount("goal"), client.ListAllCount("topic"),
		)
		for _, kind := range []string{"task", "goal", "topic"} {
			gomega.Expect(client.ListAllCount(kind)).To(gomega.Equal(1),
				"kind %s must be listed exactly once per tick", kind)
		}
	})
})

// SC3: the openable route stops re-listing per request.
//
// Five consecutive requests must cost ONE download, and the cache must be
// BOUNDED: a request after the TTL must list again. The bounded half is what
// separates a real cache from a route that listed once and then served that
// answer forever, and the exactly-1 assertion is what separates it from a route
// that never listed at all and served an empty set.
var _ = ginkgo.Describe("openable route: bounded row-set cache", func() {
	ginkgo.It("lists once across five requests, then again after the TTL", func() {
		ctx := context.Background()
		start := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtime.DateTime(start))
		client := newCountingVaultAPI(snapshotFixture())
		tick := snapshotTick(client, clock)

		for i := 0; i < 5; i++ {
			_, err := tick.Openable(ctx)
			gomega.Expect(err).To(gomega.BeNil())
		}
		fmt.Printf("after 5 requests: task=%d\n", client.ListAllCount("task"))
		gomega.Expect(client.ListAllCount("task")).To(gomega.Equal(1),
			"five requests inside the TTL must cost one list, not five")

		// Advance past the serve bound: the cache must be bounded, not permanent.
		// The bound is two tick intervals, so this fixture (no Interval set) uses
		// DefaultFlaggedTickInterval.
		clock.SetNow(libtime.DateTime(start.Add(2*DefaultFlaggedTickInterval + time.Second)))
		_, err := tick.Openable(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(client.ListAllCount("task")).To(gomega.Equal(2),
			"a request after the TTL must list again, so the cache is bounded")
	})
})
