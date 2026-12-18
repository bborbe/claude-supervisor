// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"encoding/json"
	"log"
	"net/http"

	"github.com/bborbe/claude-supervisor/pkg"
)

// TaskIndexStatsHandler serves the resume path's lookup counters as JSON.
//
// It exists because a profiler cannot prove this fix. A working index hit
// allocates almost nothing, so `taskRefIn` reads ZERO samples exactly when the
// index is doing its job — and a zero-sample window is indistinguishable from a
// window in which no resume happened at all. Measured 2026-12-12 on 0.458.0: the
// chain was absent from a 150 s profile and the total had fallen only 3 %, which
// proves nothing either way. This endpoint turns that ambiguity into an answer:
// hits > 0 says the index answered, fallbacks counts the scans.
func TaskIndexStatsHandler(holder *pkg.TaskIndexHolder, rebuilds func() int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		stats := holder.Stats()
		var rebuildCount int64
		if rebuilds != nil {
			rebuildCount = rebuilds()
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]int64{
			"index_hits":     stats.Hits,
			"scan_fallbacks": stats.Fallbacks,
			"rebuilds":       rebuildCount,
		}); err != nil {
			log.Printf("task-index stats: encode failed: %v", err)
		}
	})
}

// RegisterTaskIndexStatsIfLoopback mounts the counter endpoint behind the same
// gate the pprof surface uses.
//
// The gate is the same one and for the same reason: this route names the sessions
// the daemon has been asked about only in aggregate, but the precedent is that the
// debug surface is withheld when the listener cannot be proven loopback. Reusing
// IsLoopbackListen keeps one answer to "may this process publish debug detail".
func RegisterTaskIndexStatsIfLoopback(
	mux *http.ServeMux,
	listen string,
	holder *pkg.TaskIndexHolder,
	rebuilds func() int64,
) bool {
	if !IsLoopbackListen(listen) {
		log.Printf(
			"task-index stats NOT mounted: listen address %q is not loopback",
			listen,
		)
		return false
	}
	mux.Handle("/debug/task-index", TaskIndexStatsHandler(holder, rebuilds))
	return true
}
