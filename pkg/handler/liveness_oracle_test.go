// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/bborbe/errors"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/handler"
)

// stubHolder answers from a fixed map, so a spec's verdict does not depend on
// which sessions happen to be running on the host.
type stubHolder struct {
	states map[string]pkg.OracleHolderState
}

func (s *stubHolder) Refresh(context.Context) {}

func (s *stubHolder) Holder(_ context.Context, sid string) (pkg.OracleHolderState, string) {
	if state, ok := s.states[sid]; ok {
		return state, "stub"
	}
	return pkg.OracleHolderNone, "no live process holds it"
}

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

func (s *stubTranscript) Idle(_ context.Context, sid string) *time.Duration {
	if idle, ok := s.idle[sid]; ok {
		return &idle
	}
	return nil
}

// serveOracle runs one request through the oracle handler.
func serveOracle(
	method string,
	registry pkg.SessionRegistry,
	supervisor pkg.Supervisor,
	heartbeats pkg.HeartbeatReader,
	holder pkg.OracleHolderSource,
	cluster pkg.OracleClusterSource,
	transcript pkg.OracleTranscriptSource,
) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/1.0/liveness/oracle", nil)
	rec := httptest.NewRecorder()
	handler.LivenessOracle(registry, supervisor, heartbeats, holder, cluster, transcript).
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
				&stubHolder{}, &stubCluster{reachable: true}, &stubTranscript{})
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
		}, &stubHolder{}, &stubCluster{}, &stubTranscript{})
		Expect(rec.Code).To(Equal(http.StatusOK))
		// The registry lists nothing and the store is unreadable, so there is no
		// session to answer for — but the answer is a 200 with no confident
		// "not-live", never a 500 that hides the other sources.
		Expect(decodeOracle(rec)).To(BeEmpty())
	})

	It("is a 500 when a primary source fails", func() {
		rec := serveOracle(http.MethodGet, &stubRegistry{
			liveErr: errors.Errorf(context.Background(), "registry down"),
		}, &fakeSupervisor{}, &stubHeartbeats{}, &stubHolder{}, &stubCluster{}, &stubTranscript{})
		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
	})

	It("rejects a non-GET method", func() {
		rec := serveOracle(http.MethodPost, &stubRegistry{}, &fakeSupervisor{}, &stubHeartbeats{},
			&stubHolder{}, &stubCluster{}, &stubTranscript{})
		Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
	})
})
