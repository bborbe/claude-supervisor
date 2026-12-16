// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fixedCensusClock is the injected clock every fake snapshot stamps from.
var fixedCensusClock = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

// fixedGetter returns the fixed clock as a libtime getter.
func fixedGetter() libtime.CurrentDateTimeGetter {
	return libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime {
		return libtime.DateTime(fixedCensusClock)
	})
}

// snapshotFunc is a SnapshotSource backed by a function.
type snapshotFunc func(ctx context.Context) (Snapshot, error)

func (f snapshotFunc) Snapshot(ctx context.Context) (Snapshot, error) { return f(ctx) }

// tokenFunc is a TokenReader backed by a function.
type tokenFunc func(ctx context.Context, sessionIDs []string) map[string]int

func (f tokenFunc) Counts(ctx context.Context, sessionIDs []string) map[string]int {
	return f(ctx, sessionIDs)
}

// fleetFunc is a FleetSource backed by a function.
type fleetFunc func(ctx context.Context) (*Fleet, int, error)

func (f fleetFunc) Read(ctx context.Context) (*Fleet, int, error) { return f(ctx) }

// recordingPusher records every body and optionally fails.
type recordingPusher struct {
	mu     sync.Mutex
	bodies []string
	err    error
}

func (p *recordingPusher) Push(_ context.Context, body string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.bodies = append(p.bodies, body)
	return p.err
}

func (p *recordingPusher) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.bodies)
}

func (p *recordingPusher) body(index int) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.bodies[index]
}

// censusSnapshot builds a valid two-or-more-session snapshot at the fixed clock.
func censusSnapshot(ids ...string) Snapshot {
	inputs := make([]Input, 0, len(ids))
	for _, id := range ids {
		inputs = append(inputs, Input{SessionID: id, Entrypoint: "cli"})
	}
	return Snapshot{Sessions: inputs, Subjects: map[string]bool{}, Now: fixedCensusClock}
}

// readCensusLog reads the census log's non-empty lines.
func readCensusLog(path string) []string {
	data, err := os.ReadFile(path)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	text := strings.TrimSpace(string(data))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// fastTokenReader answers every session with a fixed count.
func fastTokenReader() TokenReader {
	return tokenFunc(func(_ context.Context, ids []string) map[string]int {
		counts := make(map[string]int, len(ids))
		for _, id := range ids {
			counts[id] = 7
		}
		return counts
	})
}

var _ = ginkgo.Describe("partial: a bounded read degrades to a marked partial push", func() {
	ginkgo.It("pushes the computable series with the marker set", func() {
		logPath := filepath.Join(ginkgo.GinkgoT().TempDir(), "census.log")
		pusher := &recordingPusher{}
		tick := &Tick{
			Source: snapshotFunc(func(ctx context.Context) (Snapshot, error) {
				<-ctx.Done()
				snap := censusSnapshot("s1", "s2")
				snap.Notes = []string{"index read did not finish: vault-api timeout"}
				return snap, ctx.Err()
			}),
			Tokens:           fastTokenReader(),
			Pusher:           pusher,
			LogPath:          logPath,
			Now:              fixedGetter(),
			Interval:         DefaultInterval,
			VaultReadTimeout: 20 * time.Millisecond,
			PushTimeout:      time.Second,
		}

		gomega.Expect(tick.Tick(context.Background())).To(gomega.Succeed())

		gomega.Expect(pusher.count()).To(gomega.Equal(1))
		body := pusher.body(0)
		gomega.Expect(body).To(gomega.ContainSubstring("claude_sessions_total 2"))
		gomega.Expect(body).To(gomega.ContainSubstring("claude_session_census_partial 1"))
		lines := readCensusLog(logPath)
		gomega.Expect(lines).To(gomega.HaveLen(1))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("fleet partial: "))
	})

	ginkgo.It("marks a fast read clean", func() {
		logPath := filepath.Join(ginkgo.GinkgoT().TempDir(), "census.log")
		pusher := &recordingPusher{}
		tick := &Tick{
			Source: snapshotFunc(func(_ context.Context) (Snapshot, error) {
				return censusSnapshot("s1", "s2"), nil
			}),
			Tokens:      fastTokenReader(),
			Pusher:      pusher,
			LogPath:     logPath,
			Now:         fixedGetter(),
			Interval:    DefaultInterval,
			PushTimeout: time.Second,
		}

		gomega.Expect(tick.Tick(context.Background())).To(gomega.Succeed())

		gomega.Expect(pusher.count()).To(gomega.Equal(1))
		gomega.Expect(pusher.body(0)).To(gomega.ContainSubstring("claude_session_census_partial 0"))
		lines := readCensusLog(logPath)
		gomega.Expect(lines).To(gomega.HaveLen(1))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("tok 15m manager="))
	})

	ginkgo.It("writes a FAIL line and pushes nothing when the registry cannot be read", func() {
		logPath := filepath.Join(ginkgo.GinkgoT().TempDir(), "census.log")
		pusher := &recordingPusher{}
		tick := &Tick{
			Source: snapshotFunc(func(_ context.Context) (Snapshot, error) {
				return Snapshot{}, os.ErrPermission
			}),
			Tokens:      fastTokenReader(),
			Pusher:      pusher,
			LogPath:     logPath,
			Now:         fixedGetter(),
			Interval:    DefaultInterval,
			PushTimeout: time.Second,
		}

		gomega.Expect(tick.Tick(context.Background())).To(gomega.HaveOccurred())

		gomega.Expect(pusher.count()).To(gomega.Equal(0))
		lines := readCensusLog(logPath)
		gomega.Expect(lines).To(gomega.HaveLen(1))
		gomega.Expect(lines[0]).To(gomega.MatchRegexp(`^.+ claude-session-census: FAIL `))
		gomega.Expect(lines[0]).NotTo(gomega.ContainSubstring("tok"))
	})

	ginkgo.It("writes no ok line when the push fails", func() {
		logPath := filepath.Join(ginkgo.GinkgoT().TempDir(), "census.log")
		pusher := &recordingPusher{err: os.ErrDeadlineExceeded}
		tick := &Tick{
			Source: snapshotFunc(func(_ context.Context) (Snapshot, error) {
				return censusSnapshot("s1", "s2"), nil
			}),
			Tokens:      fastTokenReader(),
			Pusher:      pusher,
			LogPath:     logPath,
			Now:         fixedGetter(),
			Interval:    DefaultInterval,
			PushTimeout: time.Second,
		}

		gomega.Expect(tick.Tick(context.Background())).To(gomega.HaveOccurred())

		gomega.Expect(pusher.count()).To(gomega.Equal(1))
		lines := readCensusLog(logPath)
		gomega.Expect(lines).To(gomega.HaveLen(1))
		gomega.Expect(lines[0]).To(gomega.MatchRegexp(`claude-session-census: FAIL `))
		gomega.Expect(lines[0]).NotTo(gomega.ContainSubstring("tok"))
	})

	ginkgo.It("publishes the fleet family when the classifier answers", func() {
		logPath := filepath.Join(ginkgo.GinkgoT().TempDir(), "census.log")
		pusher := &recordingPusher{}
		tick := &Tick{
			Source: snapshotFunc(func(_ context.Context) (Snapshot, error) {
				return censusSnapshot("s1"), nil
			}),
			Tokens: fastTokenReader(),
			Fleet: fleetFunc(func(_ context.Context) (*Fleet, int, error) {
				return &Fleet{
					Counts: map[string]map[string]map[string]int{
						"task": {"worker": {"live": 1}},
					},
				}, 0, nil
			}),
			Pusher:      pusher,
			LogPath:     logPath,
			Now:         fixedGetter(),
			Interval:    DefaultInterval,
			PushTimeout: time.Second,
		}

		gomega.Expect(tick.Tick(context.Background())).To(gomega.Succeed())

		body := pusher.body(0)
		gomega.Expect(body).To(gomega.ContainSubstring("claude_fleet_rows_census_ok 1"))
		gomega.Expect(body).To(gomega.ContainSubstring(`claude_fleet_rows{`))
	})

	ginkgo.It("omits the fleet rows when the classifier fails", func() {
		logPath := filepath.Join(ginkgo.GinkgoT().TempDir(), "census.log")
		pusher := &recordingPusher{}
		tick := &Tick{
			Source: snapshotFunc(func(_ context.Context) (Snapshot, error) {
				return censusSnapshot("s1"), nil
			}),
			Tokens: fastTokenReader(),
			Fleet: fleetFunc(func(_ context.Context) (*Fleet, int, error) {
				return nil, 0, os.ErrNotExist
			}),
			Pusher:      pusher,
			LogPath:     logPath,
			Now:         fixedGetter(),
			Interval:    DefaultInterval,
			PushTimeout: time.Second,
		}

		gomega.Expect(tick.Tick(context.Background())).To(gomega.Succeed())

		body := pusher.body(0)
		gomega.Expect(body).To(gomega.ContainSubstring("claude_fleet_rows_census_ok 0"))
		gomega.Expect(body).NotTo(gomega.ContainSubstring(`claude_fleet_rows{`))
	})

	ginkgo.It("publishes the same startup-kill count as the full scan from the incremental reader", func() {
		logPath := filepath.Join(ginkgo.GinkgoT().TempDir(), "census.log")
		pusher := &recordingPusher{}
		wrapperLog := filepath.Join(ginkgo.GinkgoT().TempDir(), "wrapper.log")
		writeStartupKillLines(wrapperLog, 50, 10)
		tick := &Tick{
			Source: snapshotFunc(func(_ context.Context) (Snapshot, error) {
				return censusSnapshot("s1"), nil
			}),
			Tokens:      fastTokenReader(),
			Pusher:      pusher,
			LogPath:     logPath,
			KillsPath:   wrapperLog,
			Now:         fixedGetter(),
			Interval:    DefaultInterval,
			PushTimeout: time.Second,
		}

		gomega.Expect(tick.Tick(context.Background())).To(gomega.Succeed())
		gomega.Expect(pusher.count()).To(gomega.Equal(1))
		gomega.Expect(pusher.body(0)).To(gomega.ContainSubstring("claude_fleet_startup_kills 5"))
		gomega.Expect(*StartupKills(wrapperLog, fixedCensusClock)).To(gomega.Equal(5))
	})

	ginkgo.It("does not start when the interval is zero", func() {
		calls := 0
		tick := &Tick{
			Source: snapshotFunc(func(_ context.Context) (Snapshot, error) {
				calls++
				return censusSnapshot("s1"), nil
			}),
			Tokens:   fastTokenReader(),
			Pusher:   &recordingPusher{},
			Now:      fixedGetter(),
			Interval: 0,
		}

		gomega.Expect(tick.Run(context.Background())).To(gomega.Succeed())
		gomega.Expect(calls).To(gomega.Equal(0))
	})
})
