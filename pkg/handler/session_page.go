// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"io/fs"
	"net/http"

	"github.com/bborbe/claude-supervisor/pkg"
)

// RegisterSessionPage mounts the embedded frontend at `/` and `/assets/`.
//
// Both patterns are exact on purpose: callers probe this daemon for routes an
// older build lacks and read the 404, so a catch-all page would answer them 200.
func RegisterSessionPage(mux *http.ServeMux, dist fs.FS) {
	mux.Handle("/{$}", sessionPageGuard(http.HandlerFunc(
		func(resp http.ResponseWriter, _ *http.Request) {
			index, err := fs.ReadFile(dist, "index.html")
			if err != nil {
				http.Error(resp, "frontend not built: run `make frontend`", http.StatusServiceUnavailable)
				return
			}
			// The assets carry a content hash in their name, the page does not.
			resp.Header().Set("Cache-Control", "no-cache")
			resp.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = resp.Write(index)
		},
	)))
	mux.Handle("/assets/", sessionPageGuard(http.FileServerFS(dist)))
}

// sessionPageGuard serves this machine only, and forbids framing: a foreign page
// that frames this one could trick a click onto its buttons, and such a click
// carries this page's own origin.
func sessionPageGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		if !pkg.LoopbackRequest(req) {
			resp.WriteHeader(http.StatusForbidden)
			return
		}
		resp.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
		resp.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(resp, req)
	})
}
