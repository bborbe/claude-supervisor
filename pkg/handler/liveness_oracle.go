// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"net/http"
	"strings"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// LivenessOracle serves the extended liveness oracle: every session's verdict
// as one of live / not-live / unknown / ambiguous / malformed, with the source
// the decision turned on.
//
// ⚠️ It is a SIBLING of `/api/1.0/liveness`, never a replacement. That route's
// verdicts are binary and live consumers are written against them; adding the
// three non-licensing states there would change what every existing consumer
// reads as "not live", which is the direction that authorises a resume. This
// route carries the richer answer and consumers move to it deliberately.
//
// A failure of a PRIMARY source is a 500, never a short list: an empty answer
// would read as "nothing is live". The heartbeat store is different — it is a
// source the oracle can say `unknown` about, so its failure is served as
// unreadable rather than hidden.
func LivenessOracle(
	registry pkg.SessionRegistry,
	supervisor pkg.Supervisor,
	heartbeats pkg.HeartbeatReader,
	psReader pkg.PsReader,
	cluster pkg.OracleClusterSource,
	transcript pkg.OracleTranscriptSource,
) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		if req.Method != http.MethodGet {
			writeError(resp, http.StatusMethodNotAllowed,
				errors.Errorf(ctx, "method %q not allowed", req.Method))
			return
		}

		// The gather lives in pkg.NewOracleRequest, the one place this route builds
		// its oracle request from the sources: a primary-source failure is a 500, while an unreadable
		// heartbeat store or process table degrades the answer rather than hiding
		// every session the other sources can still settle.
		request, ids, err := pkg.NewOracleRequest(
			ctx, registry, supervisor, heartbeats, psReader, cluster, transcript,
		)
		if err != nil {
			writeError(resp, http.StatusInternalServerError, err)
			return
		}

		// A caller that names its ids is answered for those ids only. The reads
		// above still run — they are per-request anyway — but the verdict
		// computation and the serialisation become proportional to the request
		// rather than to the store's history. Measured 2026-12-11: one response
		// was 288 KB and 1 480 verdicts to answer a question about one session.
		if requested := sessionFilter(req); len(requested) > 0 {
			ids = requested
		}
		request.SessionIDs = ids

		// A client that has gone gets no answer: the gather stops on cancellation,
		// and computing verdicts nobody will read is the work this check exists to
		// skip.
		if ctx.Err() != nil {
			return
		}

		verdicts := pkg.OracleVerdicts(request)
		writeJSON(resp, http.StatusOK, verdicts)
	})
}

// sessionFilter returns the session ids a caller asked about, or nil when it
// asked about none.
//
// ⚠️ Empty values are ignored rather than treated as ids: `?session=` alone is
// an unfiltered request, not a request for a session named "". Duplicates
// collapse, because a caller that repeats an id must not have that repeat
// counted as a second session.
//
// ⚠️ An unfiltered request is unchanged on purpose. The oracle is a sibling of
// `/api/1.0/liveness` and existing consumers read the full list; narrowing it
// would answer them a shorter set with no way to tell that from "not live".
func sessionFilter(req *http.Request) []string {
	values := req.URL.Query()["session"]
	if len(values) == 0 {
		return nil
	}
	filtered := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		sid := strings.TrimSpace(value)
		if sid == "" {
			continue
		}
		if _, ok := seen[sid]; ok {
			continue
		}
		seen[sid] = struct{}{}
		filtered = append(filtered, sid)
	}
	return filtered
}
