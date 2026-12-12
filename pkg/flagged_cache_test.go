// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("flagged row cache persistence", func() {
	ginkgo.Describe("save and load", func() {
		ginkgo.It("round-trips the row set and its read time", func() {
			dir := ginkgo.GinkgoT().TempDir()
			readAt := time.Date(2026, 11, 19, 13, 18, 17, 0, time.UTC)
			rows := []FlaggedRow{rowWith("agent", "headless", "Task A")}

			gomega.Expect(saveFlaggedCache(context.Background(), dir, rows, readAt)).
				To(gomega.Succeed())

			got, gotAt, ok := loadFlaggedCache(dir)
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(gotAt.Equal(readAt)).To(gomega.BeTrue())
			gomega.Expect(got).To(gomega.Equal(rows))
		})

		ginkgo.It("round-trips an empty row set, which is a real answer", func() {
			dir := ginkgo.GinkgoT().TempDir()
			readAt := time.Date(2026, 11, 19, 13, 18, 17, 0, time.UTC)

			gomega.Expect(saveFlaggedCache(context.Background(), dir, []FlaggedRow{}, readAt)).
				To(gomega.Succeed())

			got, _, ok := loadFlaggedCache(dir)
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(got).To(gomega.BeEmpty())
		})

		ginkgo.It("round-trips a nil row set, which is what an empty read marshals to", func() {
			dir := ginkgo.GinkgoT().TempDir()
			readAt := time.Date(2026, 11, 19, 13, 18, 17, 0, time.UTC)

			gomega.Expect(saveFlaggedCache(context.Background(), dir, nil, readAt)).
				To(gomega.Succeed())

			got, _, ok := loadFlaggedCache(dir)
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(got).To(gomega.BeEmpty())
		})

		ginkgo.It("treats a missing file as no cache", func() {
			_, _, ok := loadFlaggedCache(ginkgo.GinkgoT().TempDir())
			gomega.Expect(ok).To(gomega.BeFalse())
		})

		ginkgo.It("treats a corrupt file as no cache", func() {
			dir := ginkgo.GinkgoT().TempDir()
			gomega.Expect(os.WriteFile(flaggedCachePath(dir), []byte("{"), 0o600)).
				To(gomega.Succeed())

			_, _, ok := loadFlaggedCache(dir)
			gomega.Expect(ok).To(gomega.BeFalse())
		})

		ginkgo.It("treats an empty state dir as no cache", func() {
			_, _, ok := loadFlaggedCache("")
			gomega.Expect(ok).To(gomega.BeFalse())
		})
	})

	ginkgo.Describe("cache schema version", func() {
		// The first tick after an upgrade serves a cache written by the previous
		// binary, which predates the lossless row form and carries no state fields.
		// Refusing a mismatched version makes that tick open nothing instead of
		// opening every held row.
		ginkgo.It("writes the current version", func() {
			dir := ginkgo.GinkgoT().TempDir()
			readAt := time.Date(2026, 11, 30, 13, 12, 14, 0, time.UTC)
			gomega.Expect(saveFlaggedCache(context.Background(), dir, []FlaggedRow{}, readAt)).
				To(gomega.Succeed())

			body, err := os.ReadFile(flaggedCachePath(dir))
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			var file struct {
				Version int `json:"version"`
			}
			gomega.Expect(json.Unmarshal(body, &file)).To(gomega.Succeed())
			gomega.Expect(file.Version).To(gomega.Equal(flaggedCacheVersion))
		})

		ginkgo.It("refuses a cache written before the lossless format (no version)", func() {
			dir := ginkgo.GinkgoT().TempDir()
			// A pre-fix cache: no "version" key, only the JSON-tagged FlaggedRow fields.
			old := `{"read_at":"2026-11-30T13:12:14Z","rows":[{"kind":"topic","vault":"private-personal","name":"x","session_id":"s1"}]}`
			gomega.Expect(os.WriteFile(flaggedCachePath(dir), []byte(old), 0o600)).
				To(gomega.Succeed())

			_, _, ok := loadFlaggedCache(dir)
			gomega.Expect(ok).To(gomega.BeFalse())
		})

		ginkgo.It("refuses the previous schema version after RunningSet was added", func() {
			// Version 3 added `RunningSet` (and dropped Stopped/StopDate/FlagSetAt).
			// A v2 file loads with RunningSet=false, which is indistinguishable from
			// an explicit `running: false` — serving it would reopen a stopped task on
			// the first tick after deploy. The gate must refuse it.
			dir := ginkgo.GinkgoT().TempDir()
			old := `{"version":2,"read_at":"2026-11-30T13:12:14Z","rows":[]}`
			gomega.Expect(os.WriteFile(flaggedCachePath(dir), []byte(old), 0o600)).
				To(gomega.Succeed())

			_, _, ok := loadFlaggedCache(dir)
			gomega.Expect(ok).To(gomega.BeFalse())
		})

		ginkgo.It("refuses the version written before goals and topics read running_set", func() {
			// Version 4 sources `RunningSet` for goals and topics from vault-api's
			// projection. A v3 file carries `RunningSet=false` for every such row —
			// the only value those kinds could have before the field existed — so
			// serving it would hold nothing and the first tick after deploy would
			// reopen every stopped goal. The gate must refuse it.
			dir := ginkgo.GinkgoT().TempDir()
			old := `{"version":3,"read_at":"2026-12-10T13:12:14Z","rows":[]}`
			gomega.Expect(os.WriteFile(flaggedCachePath(dir), []byte(old), 0o600)).
				To(gomega.Succeed())

			_, _, ok := loadFlaggedCache(dir)
			gomega.Expect(ok).To(gomega.BeFalse())
		})

		ginkgo.It("accepts a cache at the current version", func() {
			dir := ginkgo.GinkgoT().TempDir()
			readAt := time.Date(2026, 11, 30, 13, 12, 14, 0, time.UTC)
			gomega.Expect(saveFlaggedCache(context.Background(), dir,
				[]FlaggedRow{rowWith("agent", "headless", "Task A")}, readAt)).To(gomega.Succeed())

			_, _, ok := loadFlaggedCache(dir)
			gomega.Expect(ok).To(gomega.BeTrue())
		})
	})

	ginkgo.Describe("state fields survive the round trip", func() {
		// The defect this covers (2026-11-30): the first tick after a restart opened
		// two topic managers whose pages carried a future defer_date. The cache is
		// disk-seeded and FlaggedRow tags its state fields `json:"-"`, so the
		// persisted set came back with every state field zeroed and the tick could
		// not classify the rows `deferred` — it opened them.
		ginkgo.It("carries every state field through save and load", func() {
			dir := ginkgo.GinkgoT().TempDir()
			readAt := time.Date(2026, 11, 30, 13, 12, 14, 0, time.UTC)
			rows := []FlaggedRow{{
				Kind:         "topic",
				Vault:        "private-personal",
				Name:         "Echo Sky Run",
				Role:         "manager",
				Mode:         "interactive",
				SessionID:    "a2fcfcc8-0000-0000-0000-000000000000",
				Liveness:     "ABSENT",
				FlagSetBy:    "operator",
				Cwd:          "/tmp/echo",
				Branch:       "resume",
				BlockedBy:    []string{"[[Blocker]]"},
				Refused:      []string{"manager-row"},
				Provenance:   ProvenanceOperator,
				ProgressHash: "deadbeefdeadbeef",
				ProgressTail: "waiting on the operator",
				Met:          "2/5",
				Phase:        "execution",
				DeferDate:    "2026-11-30T18:00:00+01:00",
				Deferred:     true,
				DeadPark:     true,
			}}

			gomega.Expect(saveFlaggedCache(context.Background(), dir, rows, readAt)).
				To(gomega.Succeed())

			got, gotAt, ok := loadFlaggedCache(dir)
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(gotAt.Equal(readAt)).To(gomega.BeTrue())
			gomega.Expect(got).To(gomega.HaveLen(1))
			// Equal over the whole struct proves every field survived — including
			// the eleven that are `json:"-"` on FlaggedRow and reachable only
			// through the cache DTO.
			gomega.Expect(got[0]).To(gomega.Equal(rows[0]))
		})
	})

	ginkgo.Describe("a held row in a persisted cache is skipped, not opened", func() {
		// The incident (2026-11-30): the first tick after a restart served a
		// disk-seeded set and opened two topic managers whose pages carried a future
		// defer_date. This drives a tick over a persisted-then-loaded set and asserts
		// the detail line names the held rows by key.
		ginkgo.It("names a deferred topic and an awaiting-approval task in the detail line", func() {
			readAt := time.Date(2026, 11, 30, 13, 12, 14, 0, time.UTC)
			dir := ginkgo.GinkgoT().TempDir()
			topicKey := "private-personal/topic/zz-flagged-cache-fixture"
			taskKey := "00000000-0000-0000-0000-00000000c0de"
			rows := []FlaggedRow{
				{
					Kind: "topic", Vault: "private-personal", Name: "zz-flagged-cache-fixture",
					Role: "manager", Mode: "interactive", Liveness: "ABSENT",
					DeferDate: "2026-11-30T18:00:00+01:00", Deferred: true,
				},
				{
					Kind: "task", Vault: "private-personal", Name: "zz-flagged-cache-fixture",
					Role: "agent", Mode: "headless", SessionID: taskKey, Liveness: "ABSENT",
					Phase: "todo", FlagSetBy: "agent",
				},
			}
			gomega.Expect(saveFlaggedCache(context.Background(), dir, rows, readAt)).
				To(gomega.Succeed())
			loaded, gotAt, ok := loadFlaggedCache(dir)
			gomega.Expect(ok).To(gomega.BeTrue())

			var mutex sync.Mutex
			var lines []string
			tick := &FlaggedTick{
				Reopener: &recordingReopener{},
				Now:      fixedNow(gotAt.Add(30 * time.Second)),
				Logf: func(format string, args ...any) {
					mutex.Lock()
					defer mutex.Unlock()
					lines = append(lines, fmt.Sprintf(format, args...))
				},
			}
			cache := &flaggedRowCache{}
			cache.seedFromDisk(loaded, gotAt)

			tick.tickAndLog(context.Background(), cache)

			mutex.Lock()
			defer mutex.Unlock()
			log := strings.Join(lines, "\n")
			gomega.Expect(log).To(gomega.ContainSubstring(topicKey + ": deferred"))
			gomega.Expect(log).To(gomega.ContainSubstring(taskKey + ": awaiting-approval"))
			gomega.Expect(log).To(gomega.ContainSubstring("opened=0"))
		})
	})

	ginkgo.Describe("seeding the tick from disk", func() {
		readAt := time.Date(2026, 11, 19, 13, 18, 17, 0, time.UTC)
		rows := []FlaggedRow{rowWith("agent", "headless", "Task A")}

		ginkgo.It("serves a persisted set inside the staleness bound", func() {
			dir := ginkgo.GinkgoT().TempDir()
			gomega.Expect(saveFlaggedCache(context.Background(), dir, rows, readAt)).
				To(gomega.Succeed())
			tick := &FlaggedTick{Now: fixedNow(readAt.Add(5 * time.Minute)), Logf: func(string, ...any) {}}
			cache := &flaggedRowCache{}

			tick.seedCacheFromDisk(cache, dir, DefaultFlaggedTickInterval)

			snap, _, ok, _ := cache.snapshot()
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(snap.Rows).To(gomega.Equal(rows))
			at, fromDisk := cache.persistedAge()
			gomega.Expect(fromDisk).To(gomega.BeTrue())
			gomega.Expect(at.Equal(readAt)).To(gomega.BeTrue())
		})

		ginkgo.It("refuses a persisted set older than the bound", func() {
			dir := ginkgo.GinkgoT().TempDir()
			gomega.Expect(saveFlaggedCache(context.Background(), dir, rows, readAt)).
				To(gomega.Succeed())
			var lines []string
			tick := &FlaggedTick{
				Now:  fixedNow(readAt.Add(4 * time.Hour)),
				Logf: func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) },
			}
			cache := &flaggedRowCache{}

			tick.seedCacheFromDisk(cache, dir, DefaultFlaggedTickInterval)

			_, _, ok, _ := cache.snapshot()
			gomega.Expect(ok).To(gomega.BeFalse())
			gomega.Expect(lines).To(gomega.ContainElement(
				gomega.ContainSubstring("cache refused")))
		})

		ginkgo.It("does not overwrite a row set a read already landed", func() {
			dir := ginkgo.GinkgoT().TempDir()
			gomega.Expect(saveFlaggedCache(context.Background(), dir, rows, readAt)).
				To(gomega.Succeed())
			tick := &FlaggedTick{Now: fixedNow(readAt.Add(5 * time.Minute)), Logf: func(string, ...any) {}}
			fresh := []FlaggedRow{rowWith("agent", "headless", "Fresh")}
			cache := &flaggedRowCache{}
			cache.store(fresh, nil, time.Second, readAt)

			tick.seedCacheFromDisk(cache, dir, DefaultFlaggedTickInterval)

			snap, _, _, _ := cache.snapshot()
			gomega.Expect(snap.Rows).To(gomega.Equal(fresh))
			_, fromDisk := cache.persistedAge()
			gomega.Expect(fromDisk).To(gomega.BeFalse())
		})
	})

	ginkgo.Describe("the first tick after a start", func() {
		ginkgo.It("serves the persisted set instead of logging skipped", func() {
			readAt := time.Date(2026, 11, 19, 13, 18, 17, 0, time.UTC)
			var mutex sync.Mutex
			var lines []string
			tick := &FlaggedTick{
				Reopener: &recordingReopener{},
				Now:      fixedNow(readAt.Add(30 * time.Second)),
				Logf: func(format string, args ...any) {
					mutex.Lock()
					defer mutex.Unlock()
					lines = append(lines, fmt.Sprintf(format, args...))
				},
			}
			cache := &flaggedRowCache{}
			cache.seedFromDisk([]FlaggedRow{}, readAt)

			tick.tickAndLog(context.Background(), cache)

			mutex.Lock()
			defer mutex.Unlock()
			gomega.Expect(lines).To(gomega.ContainElement(
				gomega.ContainSubstring("served persisted rows: 0 rows read 30s ago")))
			gomega.Expect(lines).NotTo(gomega.ContainElement(
				gomega.ContainSubstring("flagged-tick skipped")))
		})
	})
})

var _ = ginkgo.Describe("flagged row served-set age", func() {
	// The defect this covers (2026-11-24): a row flagged just after a refresh
	// read was absent from the tick that followed, and only reached a tick after
	// the NEXT read — up to two intervals. read_duration could not show it,
	// because it measures the read's cost, not the served set's age.
	base := time.Date(2026, 11, 24, 13, 18, 17, 0, time.UTC)

	ginkgo.It("reports rows_age= and tracks two different read ages", func() {
		cache := &flaggedRowCache{}
		cache.store([]FlaggedRow{}, nil, 0, base)

		var first []string
		firstTick := &FlaggedTick{
			Reopener: &recordingReopener{},
			Now:      fixedNow(base.Add(10 * time.Second)),
			Logf: func(format string, args ...any) {
				first = append(first, fmt.Sprintf(format, args...))
			},
		}
		firstTick.tickAndLog(context.Background(), cache)

		var second []string
		secondTick := &FlaggedTick{
			Reopener: &recordingReopener{},
			Now:      fixedNow(base.Add(5 * time.Minute)),
			Logf: func(format string, args ...any) {
				second = append(second, fmt.Sprintf(format, args...))
			},
		}
		secondTick.tickAndLog(context.Background(), cache)

		// Two different ages, so a hardcoded constant cannot satisfy this.
		gomega.Expect(strings.Join(first, "\n")).To(gomega.ContainSubstring("rows_age=10s"))
		gomega.Expect(strings.Join(second, "\n")).To(gomega.ContainSubstring("rows_age=5m0s"))
	})

	ginkgo.It("names a served set older than the bound", func() {
		cache := &flaggedRowCache{}
		cache.store([]FlaggedRow{}, nil, 0, base)
		var lines []string
		tick := &FlaggedTick{
			Reopener: &recordingReopener{},
			Interval: DefaultFlaggedTickInterval,
			Now:      fixedNow(base.Add(DefaultFlaggedTickInterval + 2*time.Minute)),
			Logf: func(format string, args ...any) {
				lines = append(lines, fmt.Sprintf(format, args...))
			},
		}

		tick.tickAndLog(context.Background(), cache)

		gomega.Expect(strings.Join(lines, "\n")).To(gomega.ContainSubstring("stale rows"))
	})

	ginkgo.It("does not name a served set inside the bound", func() {
		cache := &flaggedRowCache{}
		cache.store([]FlaggedRow{}, nil, 0, base)
		var lines []string
		tick := &FlaggedTick{
			Reopener: &recordingReopener{},
			Now:      fixedNow(base.Add(serveGrace)),
			Logf: func(format string, args ...any) {
				lines = append(lines, fmt.Sprintf(format, args...))
			},
		}

		tick.tickAndLog(context.Background(), cache)

		gomega.Expect(strings.Join(lines, "\n")).NotTo(gomega.ContainSubstring("stale rows"))
	})
})

var _ = ginkgo.Describe("phase-locking the refresh read", func() {
	start := time.Date(2026, 11, 24, 13, 0, 0, 0, time.UTC)

	ginkgo.It("keeps start-to-start at one interval whatever each read costs", func() {
		// The read's cost must not enter the schedule: a cadence derived from it
		// drifts, and the read fires more often than the tick. Measured 2026-11-24
		// on the previous shape: start-to-start was interval - lead, so the read
		// ran 1.2x-2.9x more often on an expensive predicate.
		costs := []time.Duration{
			0,
			400 * time.Millisecond,
			2 * time.Minute,
			18*time.Minute + 48*time.Second,
			90 * time.Second,
		}
		at := start.Add(DefaultFlaggedTickInterval - serveGrace)
		for i, cost := range costs {
			next := nextReadStart(start, at, DefaultFlaggedTickInterval, firstReadRetry, true)
			gomega.Expect(next.Sub(at)).To(
				gomega.Equal(DefaultFlaggedTickInterval),
				"read %d (cost %s) moved the start by %s, not %s",
				i, cost, next.Sub(at), DefaultFlaggedTickInterval,
			)
			at = next
		}
	})

	ginkgo.It("puts a live read serveGrace before the next tick", func() {
		// The first read now runs at start; once it lands, the next one returns to
		// the grid, starting serveGrace before the tick it feeds.
		next := nextReadStart(start, start, DefaultFlaggedTickInterval, firstReadRetry, true)
		gomega.Expect(next).To(gomega.Equal(start.Add(DefaultFlaggedTickInterval - serveGrace)))
	})

	ginkgo.It("skips grid points a slow read overran instead of reading at once", func() {
		interval := 5 * time.Minute
		started := start.Add(interval - serveGrace + 10*time.Second)
		next := nextReadStart(start, started, interval, firstReadRetry, true)
		gomega.Expect(next).To(gomega.Equal(start.Add(2*interval - serveGrace)))
	})
})

var _ = ginkgo.Describe("retrying the first live read after a start", func() {
	// Restart → vault-api down → vault-api up. Measured 2026-12-10: with the 5 m
	// interval of the seibert-brogrammers family the next read after a failed
	// first read was a full interval away, and the family published nothing for
	// 21 min across one wrapper start.
	start := time.Date(2026, 12, 10, 17, 37, 22, 0, time.UTC)
	interval := 5 * time.Minute

	ginkgo.It("retries a failed read after 30s, not after the interval", func() {
		next := nextReadStart(start, start, interval, firstReadRetry, false)
		gomega.Expect(next).To(gomega.Equal(start.Add(30 * time.Second)))
		gomega.Expect(next.Sub(start)).To(gomega.BeNumerically("<", interval))
	})

	ginkgo.It("keeps retrying every 30s until a read lands, then returns to the grid", func() {
		// vault-api down for the first three reads, up for the fourth.
		outcomes := []bool{false, false, false, true}
		at := start
		starts := make([]time.Time, 0, len(outcomes))
		for _, ok := range outcomes {
			starts = append(starts, at)
			at = nextReadStart(start, at, interval, firstReadRetry, ok)
		}
		gomega.Expect(starts).To(gomega.Equal([]time.Time{
			start,
			start.Add(30 * time.Second),
			start.Add(60 * time.Second),
			start.Add(90 * time.Second),
		}))
		// After the first success the schedule is the tick grid again.
		gomega.Expect(at).To(gomega.Equal(start.Add(interval - serveGrace)))
	})

	ginkgo.It("publishes the first live read once it lands", func() {
		cache := &flaggedRowCache{}
		persisted := []FlaggedRow{rowWith("agent", "headless", "Task A")}
		cache.seedFromDisk(persisted, start.Add(-6*time.Minute))
		_, fromDisk := cache.persistedAge()
		gomega.Expect(fromDisk).To(gomega.BeTrue())

		cache.store(nil, fmt.Errorf("vault-api unavailable"), time.Second, start)
		_, fromDisk = cache.persistedAge()
		gomega.Expect(fromDisk).To(gomega.BeTrue(), "a failed read must not clear the abstention")

		live := []FlaggedRow{rowWith("agent", "headless", "Task B")}
		cache.store(live, nil, time.Second, start.Add(90*time.Second))
		snap, _, ok, stale := cache.snapshot()
		_, fromDisk = cache.persistedAge()
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(stale).NotTo(gomega.HaveOccurred())
		gomega.Expect(fromDisk).To(gomega.BeFalse())
		gomega.Expect(snap.Rows).To(gomega.Equal(live))
	})
})
