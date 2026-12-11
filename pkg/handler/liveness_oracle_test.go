// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/handler"
)

// stubPs is a fixed process table, so a spec's verdict does not depend on which
// sessions happen to be running on the host.
type stubPs struct {
	table pkg.PsTable
	err   error
}

func (s *stubPs) Table(context.Context) (pkg.PsTable, error) { return s.table, s.err }

// stubCluster answers a fixed reachability.
type stubCluster struct {
	reachable bool
}

func (s *stubCluster) Reachable(context.Context) *bool {
	value := s.reachable
	return &value
}

// stubTranscript answers a fixed idle duration, or nil when it has none.
type stubTranscript struct {
	idle map[string]time.Duration
}

// Snapshot returns the stub itself: its answers are fixed, so one snapshot per
// request is the same as the stub.
func (s *stubTranscript) Snapshot(context.Context) pkg.OracleTranscriptSnapshot { return s }

func (s *stubTranscript) Idle(sid string) *time.Duration {
	if idle, ok := s.idle[sid]; ok {
		return &idle
	}
	return nil
}

// countingLister counts per-directory reads and returns no files.
type countingLister struct {
	calls atomic.Int32
}

// Dirs reports one project directory at a fixed mtime, so a second request would
// find the cache warm.
func (l *countingLister) Dirs(context.Context, string) ([]pkg.TranscriptDir, error) {
	return []pkg.TranscriptDir{{Name: "p1", Path: "/p1", ModTime: time.Unix(0, 0)}}, nil
}

func (l *countingLister) Files(context.Context, string) ([]pkg.TranscriptFile, error) {
	l.calls.Add(1)
	return nil, nil
}

// blockingLister holds the directory read open until the request is cancelled —
// the shape of a walk the client has abandoned.
type blockingLister struct {
	started chan struct{}
}

func (l *blockingLister) Dirs(ctx context.Context, _ string) ([]pkg.TranscriptDir, error) {
	close(l.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

func (l *blockingLister) Files(context.Context, string) ([]pkg.TranscriptFile, error) {
	return nil, nil
}

// serveOracle runs one request through the oracle handler.
func serveOracle(
	method string,
	registry pkg.SessionRegistry,
	supervisor pkg.Supervisor,
	heartbeats pkg.HeartbeatReader,
	psReader pkg.PsReader,
	cluster pkg.OracleClusterSource,
	transcript pkg.OracleTranscriptSource,
) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/1.0/liveness/oracle", nil)
	rec := httptest.NewRecorder()
	handler.LivenessOracle(registry, supervisor, heartbeats, psReader, cluster, transcript).
		ServeHTTP(rec, req)
	return rec
}

// decodeOracle reads the served verdicts.
func decodeOracle(rec *httptest.ResponseRecorder) []pkg.OracleVerdictResult {
	var out []pkg.OracleVerdictResult
	Expect(json.Unmarshal(rec.Body.Bytes(), &out)).To(Succeed())
	return out
}

var _ = Describe("LivenessOracle", func() {
	DescribeTable("serves the extended state for each shape",
		func(setup func() (*stubRegistry, *stubHeartbeats, *fakeSupervisor), want pkg.LivenessState) {
			registry, heartbeats, supervisor := setup()
			rec := serveOracle(http.MethodGet, registry, supervisor, heartbeats,
				&stubPs{}, &stubCluster{reachable: true}, &stubTranscript{})
			Expect(rec.Code).To(Equal(http.StatusOK))
			verdicts := decodeOracle(rec)
			Expect(verdicts).To(HaveLen(1))
			Expect(verdicts[0].State).To(Equal(want))
		},
		Entry("live when the store calls the session live",
			func() (*stubRegistry, *stubHeartbeats, *fakeSupervisor) {
				return &stubRegistry{}, &stubHeartbeats{
					rows: []pkg.HeartbeatRow{{SessionID: "s1", Live: true, Source: "mcp-timer"}},
				}, &fakeSupervisor{}
			}, pkg.LivenessLive),
		Entry("unknown, never not-live, for a live session the store holds no row for",
			func() (*stubRegistry, *stubHeartbeats, *fakeSupervisor) {
				// The registry lists the session; the store has no row for it. That
				// is the coverage gap, and the answer is unknown — never not-live,
				// because not-live would authorise a resume onto a live session.
				return &stubRegistry{
					live: []pkg.RegistryEntry{{SessionID: "s1", PID: 4242}},
				}, &stubHeartbeats{}, &fakeSupervisor{}
			}, pkg.LivenessUnknown),
	)

	It("serves unknown for every session when the store could not be read", func() {
		rec := serveOracle(http.MethodGet, &stubRegistry{}, &fakeSupervisor{}, &stubHeartbeats{
			err: errors.Errorf(context.Background(), "store down"),
		}, &stubPs{}, &stubCluster{}, &stubTranscript{})
		Expect(rec.Code).To(Equal(http.StatusOK))
		// The registry lists nothing and the store is unreadable, so there is no
		// session to answer for — but the answer is a 200 with no confident
		// "not-live", never a 500 that hides the other sources.
		Expect(decodeOracle(rec)).To(BeEmpty())
	})

	It("is a 500 when a primary source fails", func() {
		rec := serveOracle(http.MethodGet, &stubRegistry{
			liveErr: errors.Errorf(context.Background(), "registry down"),
		}, &fakeSupervisor{}, &stubHeartbeats{}, &stubPs{}, &stubCluster{}, &stubTranscript{})
		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
	})

	It("lists the transcript tree once per request, not once per session id", func() {
		var rows []pkg.HeartbeatRow
		for _, sid := range []string{"s1", "s2", "s3", "s4", "s5", "s6"} {
			rows = append(rows, pkg.HeartbeatRow{SessionID: sid, Live: false, Source: "mcp-timer"})
		}
		lister := &countingLister{}
		source := pkg.NewTranscriptSourceWithLister(GinkgoT().TempDir(), lister, libtime.NewCurrentDateTime())

		rec := serveOracle(http.MethodGet, &stubRegistry{}, &fakeSupervisor{},
			&stubHeartbeats{rows: rows}, &stubPs{}, &stubCluster{}, source)

		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(decodeOracle(rec)).To(HaveLen(6))
		Expect(lister.calls.Load()).To(Equal(int32(1)))
	})

	It("stops a request whose client has gone instead of listing on for nobody", func() {
		lister := &blockingLister{started: make(chan struct{})}
		source := pkg.NewTranscriptSourceWithLister(GinkgoT().TempDir(), lister, libtime.NewCurrentDateTime())
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		req := httptest.NewRequest(http.MethodGet, "/api/1.0/liveness/oracle", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			handler.LivenessOracle(&stubRegistry{}, &fakeSupervisor{}, &stubHeartbeats{
				rows: []pkg.HeartbeatRow{{SessionID: "s1", Source: "mcp-timer"}},
			}, &stubPs{}, &stubCluster{}, source).ServeHTTP(rec, req)
		}()

		Eventually(lister.started).Should(BeClosed())
		cancel()

		// The handler returns within 100 ms of the cancel and writes no answer:
		// the listing gave up, and nobody is left to read a verdict.
		Eventually(done, 100*time.Millisecond).Should(BeClosed())
		Expect(rec.Body.Len()).To(BeZero())
	})

	It("rejects a non-GET method", func() {
		rec := serveOracle(http.MethodPost, &stubRegistry{}, &fakeSupervisor{}, &stubHeartbeats{},
			&stubPs{}, &stubCluster{}, &stubTranscript{})
		Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
	})
})
