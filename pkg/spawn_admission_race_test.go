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

// raceLedger is a LedgerReader whose row set grows as concurrent spawns file
// their rows. Its own bookkeeping is mutex-guarded on purpose: the race under
// test is the one in the admission path, and a test fake that raced with itself
// would report it in the wrong place.
type raceLedger struct {
	mu   sync.Mutex
	rows []LedgerRow
}

// Rows returns a snapshot, so a reader never holds the lock while counting.
func (l *raceLedger) Rows(context.Context) ([]LedgerRow, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]LedgerRow, len(l.rows))
	copy(out, l.rows)
	return out, nil
}

// Post files the row that makes a spawn countable.
func (l *raceLedger) Post(_ context.Context, _ string, row LedgerRow) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rows = append(l.rows, row)
	return nil
}

// Patch is unused here; a resume is not what this file exercises.
func (l *raceLedger) Patch(context.Context, string, LedgerPatch) error { return nil }

// count reports how many rows have landed.
func (l *raceLedger) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.rows)
}

// notYetLiveHeartbeats reports NO live sessions.
//
// That is the headless path's real ordering: pkg/open_headless.go records the
// spawn row straight after Supervisor.Spawn returns, while registration and the
// first heartbeat come later. A spawned session therefore has a ledger row and
// is not yet live, so `countWorkersByMode` skips it at the `cen.live` gate.
//
// ⚠️ Reporting a spawned session as live would make this test pass for the wrong
// reason: the row would be counted on the next pass whatever the admission path
// does, so a mutex-only fix (or a reservation nothing counts) would go green.
// Reporting nothing live leaves the reservation as the only thing that can make
// an in-flight spawn countable.
type notYetLiveHeartbeats struct{}

func (notYetLiveHeartbeats) Rows(context.Context) ([]HeartbeatRow, error) {
	return nil, nil
}

// raceConfig builds a coherent worker config: the two mode children sum to the
// worker total at both thresholds (the nesting invariant refuses anything else),
// and the start-rate pacer is switched off so this file measures admission only.
// SC4 covers the pacer separately.
func raceConfig(soft, hard int) string {
	return fmt.Sprintf(
		`{"spawn":{"maxConcurrent":%d,"maxConcurrentHard":%d,"maxHeadless":%d,`+
			`"maxHeadlessHard":%d,"maxInteractive":0,"maxInteractiveHard":0,`+
			`"maxStartsPerMinute":0}}`,
		soft, hard, soft, hard,
	)
}

var _ = ginkgo.Describe("spawn admission under concurrency", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	// SC1's reproduction. Every racer reaches the admission decision before any
	// of them files a row, which is exactly the window the guard leaves open: the
	// count is read from a ledger that no in-flight spawn has written to yet.
	//
	// On the unfixed build every racer observes a count of zero and is admitted,
	// so the fleet ends up at `racers`, well past the cap. With a counted
	// reservation, the cap holds.
	ginkgo.It("admits exactly the cap when N spawns race the same count", func() {
		const cap = 2
		const racers = 8

		ledger := &raceLedger{}
		caps := testCaps(
			ledger,
			notYetLiveHeartbeats{},
			writeSpawnConfig(raceConfig(cap, cap+1)),
			ginkgo.GinkgoT().TempDir(),
		)

		var (
			mu       sync.Mutex
			admitted int
			wg       sync.WaitGroup
		)
		start := make(chan struct{})

		for i := 0; i < racers; i++ {
			wg.Add(1)
			go func(n int) {
				defer wg.Done()
				// One barrier so all racers reach the guard together; without it the
				// test would measure scheduling order rather than the window.
				<-start
				if _, err := enforceSpawnCaps(ctx, caps, SpawnModeHeadless, nil, false); err != nil {
					return
				}
				mu.Lock()
				admitted++
				mu.Unlock()
				// The spawn becomes visible only now: the row lands after the guard
				// has already returned nil, which is the headless path's ordering.
				_ = ledger.Post(ctx, "", LedgerRow{
					SessionID: fmt.Sprintf("racer-%d", n),
					Mode:      SpawnModeHeadless,
				})
			}(i)
		}

		close(start)
		wg.Wait()

		ginkgo.GinkgoWriter.Printf(
			"cap=%d racers=%d admitted=%d rows=%d\n", cap, racers, admitted, ledger.count(),
		)
		gomega.Expect(admitted).To(gomega.Equal(cap),
			"the cap bounds the population, so concurrent admissions must not exceed it")
		gomega.Expect(ledger.count()).To(gomega.Equal(cap))
	})

	// The A2A path does not go through enforceSpawnCaps — enforceWorkerCaps calls
	// the axes itself — so the shared guard's fix does not reach it. This is the
	// second site SC1/SC2 require, raced the same way.
	ginkgo.It("admits exactly the cap on the A2A path too", func() {
		const cap = 2
		const racers = 8

		ledger := &raceLedger{}
		caps := testCaps(
			ledger,
			notYetLiveHeartbeats{},
			writeSpawnConfig(raceConfig(cap, cap+1)),
			ginkgo.GinkgoT().TempDir(),
		)
		server := &RosterToolServer{Caps: caps}

		var (
			mu       sync.Mutex
			admitted int
			wg       sync.WaitGroup
		)
		start := make(chan struct{})

		for i := 0; i < racers; i++ {
			wg.Add(1)
			go func(n int) {
				defer wg.Done()
				<-start
				if _, err := server.enforceWorkerCaps(ctx, spawnAgentArgs{}, ""); err != nil {
					return
				}
				mu.Lock()
				admitted++
				mu.Unlock()
				_ = ledger.Post(ctx, "", LedgerRow{
					SessionID: fmt.Sprintf("a2a-%d", n),
				})
			}(i)
		}

		close(start)
		wg.Wait()

		gomega.Expect(admitted).To(gomega.Equal(cap),
			"the A2A path admits the same population, so it must respect the same cap")
		gomega.Expect(ledger.count()).To(gomega.Equal(cap))
	})

	// The lifecycle half of SC3. A reservation is only correct while its spawn is
	// in flight; once the session is live the ledger row counts it, and keeping the
	// reservation would count one worker twice — refusing a spawn the cap should
	// admit. This asserts the count, because the total is where a double count shows
	// and admission alone cannot distinguish 1 from 2 when the cap is higher.
	ginkgo.It("releases the reservation once its session is live", func() {
		ledger := &raceLedger{}
		beats := &mutableHeartbeats{}
		caps := testCaps(
			ledger,
			beats,
			writeSpawnConfig(raceConfig(2, 3)),
			ginkgo.GinkgoT().TempDir(),
		)

		reservation, err := enforceSpawnCaps(ctx, caps, SpawnModeHeadless, nil, false)
		gomega.Expect(err).To(gomega.BeNil())

		// The spawn's row lands, and the caller binds the reservation to it — the
		// ordering every real call site uses.
		gomega.Expect(ledger.Post(ctx, "", LedgerRow{
			SessionID: "spawned",
			Mode:      SpawnModeHeadless,
		})).To(gomega.Succeed())
		bindReservation(caps, reservation, "spawned")

		// Not live yet: the row is skipped by the census, so the reservation is the
		// only thing counting this spawn.
		count, err := caps.countWorkers(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(count).To(gomega.Equal(1),
			"an in-flight spawn is counted once, by its reservation")

		// Live now: the row counts it, so the reservation must be gone. A count of 2
		// here is the double count the review blocked on.
		beats.set(liveBeat("spawned"))
		count, err = caps.countWorkers(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(count).To(gomega.Equal(1),
			"a live spawn is counted once, by its row — not twice by row and reservation")
	})
	// The tab path's window. `open_tab.go` binds the reservation BEFORE it posts
	// the ledger row, so a census pass can land while the session is already live
	// but has no row yet. The row loop iterates ROWS, so it counts nothing there;
	// if the reservation released on liveness alone the spawn would be counted ZERO
	// times and the next admission would sail over the cap — the exact race this
	// PR closes. This is the reproduction: it fails on a liveness-only release.
	ginkgo.It("keeps counting a bound reservation until its ledger row lands", func() {
		ledger := &raceLedger{}
		beats := &mutableHeartbeats{}
		caps := testCaps(
			ledger,
			beats,
			writeSpawnConfig(raceConfig(2, 3)),
			ginkgo.GinkgoT().TempDir(),
		)

		reservation, err := enforceSpawnCaps(ctx, caps, SpawnModeInteractive, nil, false)
		gomega.Expect(err).To(gomega.BeNil())

		// The tab path's ordering: bind first, post the row after.
		bindReservation(caps, reservation, "opened")
		// The pane's session is live now, but postLedger has not run.
		beats.set(liveBeat("opened"))

		count, err := caps.countWorkers(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(count).To(gomega.Equal(1),
			"a live session with no ledger row yet must still count, through its reservation — "+
				"releasing on liveness alone counts it zero times and reopens the admission race")

		// postLedger lands: the row now counts the spawn, so the reservation must go
		// and the total must stay at one rather than double-count.
		gomega.Expect(ledger.Post(ctx, "", LedgerRow{
			SessionID: "opened",
			Mode:      SpawnModeInteractive,
		})).To(gomega.Succeed())

		count, err = caps.countWorkers(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(count).To(gomega.Equal(1),
			"once the row is counted the reservation is released, so the spawn counts once")
	})

	// The A2A path checks with mode "" (a cluster worker answers to the worker
	// total and the session backstop, not to a mode sub-cap) but the population it
	// belongs to is `a2a`. Charging its reservation to the interactive sub-cap
	// would let a burst of A2A spawns refuse legitimate interactive ones — so the
	// bucket is asserted here, at the call site, not just the guard's own count.
	ginkgo.It("charges an A2A admission to the a2a bucket, not interactive", func() {
		ledger := &raceLedger{}
		caps := testCaps(
			ledger,
			notYetLiveHeartbeats{},
			writeSpawnConfig(raceConfig(4, 6)),
			ginkgo.GinkgoT().TempDir(),
		)
		server := &RosterToolServer{Caps: caps}

		_, err := server.enforceWorkerCaps(ctx, spawnAgentArgs{}, "")
		gomega.Expect(err).To(gomega.BeNil())

		counts, err := caps.countWorkersByMode(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(counts.A2A).To(gomega.Equal(1),
			"an in-flight A2A spawn is charged to the a2a bucket")
		gomega.Expect(counts.Interactive).To(gomega.Equal(0),
			"and must NOT consume the interactive sub-cap")
	})

	// The window must outlast the pacer, or the reservation expires while the
	// spawn is still waiting and the race reopens. MaxStartDelay is 5 min and the
	// reservation is taken BEFORE ReserveStart runs, so a 60 s window was too short
	// — a paced burst outlived it. This advances the clock past the old 60 s bound
	// and asserts the reservation still counts.
	ginkgo.It("outlives the start-rate pacer's own wait", func() {
		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtime.DateTime(time.Unix(0, 0)))

		ledger := &raceLedger{}
		caps := testCaps(
			ledger,
			notYetLiveHeartbeats{},
			writeSpawnConfig(raceConfig(2, 3)),
			ginkgo.GinkgoT().TempDir(),
		)
		caps.now = clock

		reservation, err := enforceSpawnCaps(ctx, caps, SpawnModeHeadless, nil, false)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(reservation).NotTo(gomega.BeEmpty())

		// Still inside the pacer's maximum wait: the spawn has not happened yet, so
		// the reservation must still be counting it.
		clock.SetNow(libtime.DateTime(time.Unix(0, 0).Add(MaxStartDelay)))
		count, err := caps.countWorkers(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(count).To(gomega.Equal(1),
			"the reservation must outlast MaxStartDelay, or a paced spawn stops being counted mid-wait")

		// Past the bound: the stale sweep reclaims it, so a spawn that never arrives
		// cannot hold a slot forever.
		clock.SetNow(libtime.DateTime(time.Unix(0, 0).Add(admissionReservationWindow + time.Second)))
		count, err = caps.countWorkers(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(count).To(gomega.Equal(0), "the stale sweep still bounds it")
	})

	// The failure half of SC3's release clause. A spawn that never produced a
	// session would otherwise hold its slot for the whole window — the leak a
	// refused manager spawn had, where the worker reservation was taken before the
	// manager cap refused.
	ginkgo.It("releases the reservation when the spawn never produced a session", func() {
		ledger := &raceLedger{}
		caps := testCaps(
			ledger,
			notYetLiveHeartbeats{},
			writeSpawnConfig(raceConfig(2, 3)),
			ginkgo.GinkgoT().TempDir(),
		)

		reservation, err := enforceSpawnCaps(ctx, caps, SpawnModeHeadless, nil, false)
		gomega.Expect(err).To(gomega.BeNil())

		count, err := caps.countWorkers(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(count).To(gomega.Equal(1), "the admission holds one slot")

		releaseReservation(caps, reservation)

		count, err = caps.countWorkers(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(count).To(gomega.Equal(0),
			"a spawn that produced no session must not keep holding a slot")
	})
	// SC4's behavioural half. The unit suite calls ReserveStart directly, so it stays
	// green on a build that no longer calls it from the admission path — this drives
	// the pacer through the guard's own entry point and measures the wait.
	ginkgo.It("paces two back-to-back admissions through the guard", func() {
		var (
			mu    sync.Mutex
			waits []time.Duration
		)
		caps := testCaps(
			&raceLedger{},
			notYetLiveHeartbeats{},
			writeSpawnConfig(`{"spawn":{"maxStartsPerMinute":60}}`),
			ginkgo.GinkgoT().TempDir(),
		)
		caps.sleep = func(_ context.Context, d time.Duration) error {
			mu.Lock()
			defer mu.Unlock()
			waits = append(waits, d)
			return nil
		}

		// The first start has no stamp to pace against; the second, immediately
		// after, must wait one interval. 60 starts/min => a 1s interval.
		_, err := enforceSpawnCaps(ctx, caps, SpawnModeHeadless, nil, false)
		gomega.Expect(err).To(gomega.BeNil())
		_, err = enforceSpawnCaps(ctx, caps, SpawnModeHeadless, nil, false)
		gomega.Expect(err).To(gomega.BeNil())

		mu.Lock()
		defer mu.Unlock()
		gomega.Expect(waits).To(gomega.HaveLen(1),
			"only the second admission waits; the first has no stamp to pace against")
		// The wait is the pacer's own window, not merely non-zero: 60 starts/min
		// derives a 1s interval, and the injected clock does not advance, so the
		// second start waits the full interval. A pacer that slept the wrong value
		// would pass a `> 0` assertion and fail this one.
		gomega.Expect(waits[0]).To(gomega.Equal(time.Second),
			"the admission path must pace by the configured window, not by any amount")
	})
})

// mutableHeartbeats is a HeartbeatReader whose live set a test can change, so the
// same spawn can be observed first in-flight and then live.
type mutableHeartbeats struct {
	mu   sync.Mutex
	live []HeartbeatRow
}

func (h *mutableHeartbeats) Rows(context.Context) ([]HeartbeatRow, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.live, nil
}

func (h *mutableHeartbeats) set(rows ...HeartbeatRow) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.live = rows
}
