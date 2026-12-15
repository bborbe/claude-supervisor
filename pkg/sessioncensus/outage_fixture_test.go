// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// mutableGetterClock is the injected clock a simulated outage advances between
// ticks. It exposes the raw time as well as the getter, so a spec can assert
// against the exact epoch it rendered.
type mutableGetterClock struct {
	getter libtime.CurrentDateTimeGetter
	at     func() time.Time
}

func newMutableGetterClock(start time.Time) (*mutableGetterClock, func(time.Time)) {
	current := start
	clock := &mutableGetterClock{
		getter: libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime {
			return libtime.DateTime(current)
		}),
		at: func() time.Time { return current },
	}
	return clock, func(next time.Time) { current = next }
}

// now is the clock's current instant.
func (c *mutableGetterClock) now() time.Time { return c.at() }

// outagePushgateway stands in for the nuke-prod Pushgateway. It accepts every
// push until the outage flag is set, then answers 500 for each one — the arm
// DoD1 induces with an /etc/hosts blackhole, reproduced in-process so the
// evidence shape can be exercised without the live daemon.
type outagePushgateway struct {
	mu     sync.Mutex
	down   bool
	bodies []string
	server *httptest.Server
}

func newOutagePushgateway() *outagePushgateway {
	gateway := &outagePushgateway{}
	gateway.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		gateway.mu.Lock()
		defer gateway.mu.Unlock()
		if gateway.down {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		gateway.bodies = append(gateway.bodies, string(body))
		w.WriteHeader(http.StatusOK)
	}))
	return gateway
}

func (g *outagePushgateway) setDown(down bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.down = down
}

// landed is every body the gateway accepted, in the order it accepted them.
func (g *outagePushgateway) landed() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.bodies...)
}

func (g *outagePushgateway) close() { g.server.Close() }

// staticCredentials answers a fixed pair, or the configured error — the arm a
// TeamVault timeout takes, which aborts before any HTTP request.
type staticCredentials struct {
	mu   sync.Mutex
	fail error
}

func (c *staticCredentials) Credentials(_ context.Context) (Credentials, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail != nil {
		return Credentials{}, c.fail
	}
	return Credentials{Username: "census", Password: "secret"}, nil
}

func (c *staticCredentials) setFail(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fail = err
}

// countCensusLines counts the log lines carrying one outcome token.
func countCensusLines(path, token string) int {
	count := 0
	for _, line := range readCensusLog(path) {
		if strings.Contains(line, "claude-session-census: "+token) {
			count++
		}
	}
	return count
}

// lastFlushLine returns the final FLUSH line, or "" when none was written.
func lastFlushLine(path string) string {
	flush := ""
	for _, line := range readCensusLog(path) {
		if strings.Contains(line, "FLUSH ") {
			flush = line
		}
	}
	return flush
}

// flushLastSuccess reads the `last_success=<epoch>` slot off a FLUSH line.
func flushLastSuccess(line string) int64 {
	_, rest, found := strings.Cut(line, "last_success=")
	gomega.Expect(found).To(gomega.BeTrue(), "the FLUSH line must carry a last_success slot")
	value, err := strconv.ParseInt(strings.TrimSpace(rest), 10, 64)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return value
}

var _ = ginkgo.Describe("simulated outage: the DoD2 evidence shape, without the live daemon", func() {
	var (
		ctx     context.Context
		gateway *outagePushgateway
		creds   *staticCredentials
		logPath string
		dir     string
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		gateway = newOutagePushgateway()
		creds = &staticCredentials{}
		temp := ginkgo.GinkgoT().TempDir()
		logPath = filepath.Join(temp, "census.log")
		dir = filepath.Join(temp, "session-census-buffer")
	})

	ginkgo.AfterEach(func() { gateway.close() })

	// newOutageTick wires the REAL PushgatewayPusher against the simulated
	// gateway: the credential read, the HTTP PUT, the frozen group and the
	// status-code check all run exactly as they do against nuke-prod. Only the
	// server and the clock are substituted.
	newOutageTick := func(getter *mutableGetterClock) *Tick {
		return &Tick{
			Source: snapshotFunc(func(_ context.Context) (Snapshot, error) {
				return Snapshot{
					Sessions: []Input{
						{SessionID: "s1", Entrypoint: "cli"},
						{SessionID: "s2", Entrypoint: "cli"},
					},
					Subjects: map[string]bool{},
					Now:      getter.now(),
				}, nil
			}),
			Tokens: fastTokenReader(),
			Pusher: PushgatewayPusher{
				URL:         gateway.server.URL,
				Credentials: creds,
				Client:      gateway.server.Client(),
				Timeout:     time.Second,
			},
			Buffer:      &Buffer{Dir: dir},
			LogPath:     logPath,
			Now:         getter.getter,
			Interval:    DefaultInterval,
			PushTimeout: time.Second,
		}
	}

	ginkgo.It("buffers every failed tick, then replays the stored bytes on recovery", func() {
		start := time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)
		getter, advance := newMutableGetterClock(start)
		tick := newOutageTick(getter)

		// ── the outage: three ticks at 60 s spacing, as DoD1 induces for ≥ 3 min
		gateway.setDown(true)
		outageEpochs := make([]int64, 0, 3)
		for i := 0; i < 3; i++ {
			advance(start.Add(time.Duration(i) * time.Minute))
			gomega.Expect(tick.Tick(ctx)).NotTo(gomega.Succeed())
			outageEpochs = append(outageEpochs, getter.now().Unix())
		}

		// DoD2 clause 1: the FAIL count rises by ≥ 3 with no ok line inside the window.
		gomega.Expect(countCensusLines(logPath, "FAIL ")).To(gomega.Equal(3))
		gomega.Expect(countCensusLines(logPath, "ok ")).To(gomega.Equal(0))
		gomega.Expect(gateway.landed()).To(gomega.BeEmpty())

		// DoD2 clause 2: the buffer holds ≥ 3 files during the outage.
		gomega.Expect(tick.Buffer.Len(ctx)).To(gomega.Equal(3))
		buffered, err := tick.Buffer.Entries(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		hashes := make([]string, 0, len(buffered))
		storedBodies := make([]string, 0, len(buffered))
		for _, entry := range buffered {
			hashes = append(hashes, entry.Hash)
			body, readErr := os.ReadFile(entry.Path)
			gomega.Expect(readErr).NotTo(gomega.HaveOccurred())
			storedBodies = append(storedBodies, string(body))
		}

		// ── recovery: the next tick that lands replays the queue, then pushes its own
		gateway.setDown(false)
		advance(start.Add(3 * time.Minute))
		gomega.Expect(tick.Tick(ctx)).To(gomega.Succeed())

		landed := gateway.landed()
		gomega.Expect(landed).To(gomega.HaveLen(4), "three replayed bodies plus this tick's own")

		// The replayed bodies are the STORED BYTES, not a re-render: a body
		// rendered at flush time would carry the flush clock and differ here.
		gomega.Expect(landed[:3]).To(gomega.Equal(storedBodies))
		gomega.Expect(landed[3]).NotTo(gomega.Equal(storedBodies[2]), "the tick's own body is a fresh render")

		// DoD2 clause 3: replayed=<n> equals the rise, with the recorded hashes.
		flush := lastFlushLine(logPath)
		gomega.Expect(flush).NotTo(gomega.BeEmpty())
		gomega.Expect(flush).To(gomega.ContainSubstring("replayed=3"))
		for _, hash := range hashes {
			gomega.Expect(flush).To(gomega.ContainSubstring(hash))
		}

		// DoD2 clause 4: last_success reads INSIDE the outage window, not at the
		// flush. The flush clock is start+3m; the newest buffered body is start+2m.
		epoch := flushLastSuccess(flush)
		gomega.Expect(epoch).To(gomega.BeNumerically(">=", outageEpochs[0]))
		gomega.Expect(epoch).To(gomega.Equal(outageEpochs[2]))
		gomega.Expect(epoch).To(gomega.BeNumerically("<", start.Add(3*time.Minute).Unix()))

		// DoD2 clause 5: the buffer directory is empty afterwards.
		gomega.Expect(tick.Buffer.Len(ctx)).To(gomega.Equal(0))
		names, readErr := os.ReadDir(dir)
		gomega.Expect(readErr).NotTo(gomega.HaveOccurred())
		gomega.Expect(names).To(gomega.BeEmpty())
	})

	ginkgo.It("buffers the TeamVault arm too, which aborts before any request", func() {
		// DoD1 states its live proof covers only the Pushgateway arm. This pins
		// the other one: a credential timeout is buffered on the same path.
		start := time.Date(2026, 12, 11, 16, 7, 0, 0, time.UTC)
		getter, _ := newMutableGetterClock(start)
		tick := newOutageTick(getter)
		creds.setFail(fmt.Errorf(
			"teamvault-cli password: run teamvault-cli failed: context deadline exceeded",
		))

		gomega.Expect(tick.Tick(ctx)).NotTo(gomega.Succeed())

		gomega.Expect(gateway.landed()).To(gomega.BeEmpty(), "no request is made when the credential read fails")
		gomega.Expect(tick.Buffer.Len(ctx)).To(gomega.Equal(1))
		lines := readCensusLog(logPath)
		gomega.Expect(lines[len(lines)-1]).To(gomega.ContainSubstring("FAIL read pushgateway credential"))
	})
})
