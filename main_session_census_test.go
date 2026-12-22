// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	stderrors "errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/sessioncensus"
)

// censusTestSource answers an immediate one-session snapshot.
type censusTestSource struct {
	now time.Time
}

func (s censusTestSource) Snapshot(_ context.Context) (sessioncensus.Snapshot, error) {
	return sessioncensus.Snapshot{
		Sessions: []sessioncensus.Input{{SessionID: "s1", Entrypoint: "cli"}},
		Subjects: map[string]bool{},
		Now:      s.now,
	}, nil
}

// censusTestTokens answers every session with a fixed count.
type censusTestTokens struct{}

func (censusTestTokens) Counts(_ context.Context, ids []string) map[string]int {
	counts := make(map[string]int, len(ids))
	for _, id := range ids {
		counts[id] = 3
	}
	return counts
}

// censusTestFleet answers an empty family without shelling out.
type censusTestFleet struct{}

func (censusTestFleet) Read(_ context.Context) (*sessioncensus.Fleet, int, error) {
	return &sessioncensus.Fleet{Counts: map[string]map[string]map[string]int{}}, 0, nil
}

// censusTestPusher records every body.
type censusTestPusher struct {
	mu     sync.Mutex
	bodies []string
}

func (p *censusTestPusher) Push(_ context.Context, body string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.bodies = append(p.bodies, body)
	return nil
}

func (p *censusTestPusher) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.bodies)
}

var _ = ginkgo.Describe("wiring: the census tick is started and does work", func() {
	ginkgo.It("pushes and logs at least once when run", func() {
		logPath := filepath.Join(ginkgo.GinkgoT().TempDir(), "census.log")
		interval := 25 * time.Millisecond
		pushgateway := "http://127.0.0.1:1"
		flags := sessionCensusFlags{interval: &interval, pushgateway: &pushgateway}
		now := libtime.NewCurrentDateTime()
		pusher := &censusTestPusher{}

		tick := newSessionCensusTickWith(flags, now, nil, nil, nil, nil, sessionCensusDeps{
			Source: censusTestSource{now: now.Now().Time()},
			Tokens: censusTestTokens{},
			Fleet:  censusTestFleet{},
			Kills:  func() *int { return nil },
			Pusher: pusher,
			// A real buffer here would be the operator's own state directory, and
			// this test's pusher always succeeds — so the tick would replay and
			// DELETE whatever the live daemon had buffered during an outage.
			Buffer: &sessioncensus.Buffer{Dir: filepath.Join(ginkgo.GinkgoT().TempDir(), "buffer")},
		})
		gomega.Expect(tick).NotTo(gomega.BeNil())
		gomega.Expect(tick.Buffer.Dir).NotTo(gomega.Equal(
			expandHome("~/.claude/state/claude-wrapper/session-census-buffer"),
		), "the wiring test must never drive the production buffer directory")
		tick.LogPath = logPath

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- tick.Run(ctx) }()
		time.Sleep(150 * time.Millisecond)
		cancel()

		gomega.Expect(stderrors.Is(<-done, context.Canceled)).To(gomega.BeTrue())

		data, err := os.ReadFile(logPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		trimmed := strings.TrimSpace(string(data))
		var lines []string
		if trimmed != "" {
			lines = strings.Split(trimmed, "\n")
		}
		pushes := pusher.count()
		fmt.Printf("push=%d line=%d\n", pushes, len(lines))
		gomega.Expect(pushes).To(gomega.BeNumerically(">=", 1))
		gomega.Expect(len(lines)).To(gomega.BeNumerically(">=", 1))
	})
})
