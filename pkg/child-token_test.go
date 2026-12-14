// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// A spawned child is stripped of CLAUDE_CODE_SESSION_ID, so it has no resolved_by
// to answer with. The token minted for it at spawn is what makes its answer
// verifiable, and the registration is what lets the controller check the pair.
var _ = ginkgo.Describe("child token", func() {
	ginkgo.It("mints a 256-bit hex token", func() {
		token, err := mintChildToken()
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(token).To(gomega.HaveLen(64))
	})

	ginkgo.It("mints a different token each call", func() {
		first, err := mintChildToken()
		gomega.Expect(err).To(gomega.BeNil())
		second, err := mintChildToken()
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(first).NotTo(gomega.Equal(second))
	})

	ginkgo.It("registers the session and token pair with the controller", func() {
		var got map[string]string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gomega.Expect(r.URL.Path).To(gomega.Equal("/api/1.0/attention-child-token"))
			gomega.Expect(r.Method).To(gomega.Equal(http.MethodPost))
			gomega.Expect(json.NewDecoder(r.Body).Decode(&got)).To(gomega.Succeed())
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		gomega.Expect(registerChildToken(context.Background(), server.URL, "child-1", "tok-a")).To(gomega.Succeed())
		gomega.Expect(got).To(gomega.Equal(map[string]string{"session_id": "child-1", "token": "tok-a"}))
	})

	// ⚠️ The controller compares this header in constant time and refuses the
	// registration without it. It was omitted once, and because the rejection was
	// logged at V(2) and returned as nil, every registration failed silently — the
	// child's answers read unverified and every session-record write for it was
	// refused 403 with nothing on the daemon saying why.
	ginkgo.It("sends the spawner credential the controller requires", func() {
		var gotHeader string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotHeader = r.Header.Get(SpawnerTokenHeader)
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		ginkgo.GinkgoT().Setenv(SpawnerTokenEnv, "spawner-secret")

		gomega.Expect(registerChildToken(context.Background(), server.URL, "child-1", "tok-a")).
			To(gomega.Succeed())
		gomega.Expect(gotHeader).To(gomega.Equal("spawner-secret"))
	})

	// Unset is the unchanged path: the header is simply absent, exactly as it was
	// before this fix, so a machine without the credential behaves as it always did.
	ginkgo.It("sends no credential when none is configured", func() {
		var gotHeader string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotHeader = r.Header.Get(SpawnerTokenHeader)
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		ginkgo.GinkgoT().Setenv(SpawnerTokenEnv, "")

		gomega.Expect(registerChildToken(context.Background(), server.URL, "child-1", "tok-a")).
			To(gomega.Succeed())
		gomega.Expect(gotHeader).To(gomega.BeEmpty())
	})

	// A refused registration is logged, never returned as a spawn failure: the
	// child is already running and an unregistered token only degrades its audit.
	ginkgo.It("does not fail when the controller rejects the registration", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
		}))
		defer server.Close()

		gomega.Expect(registerChildToken(context.Background(), server.URL, "child-1", "tok-a")).To(gomega.Succeed())
	})

	// The rejection must reach the operator's log. glog's default sink is
	// os.TempDir(), so a V(0) line landed in a $TMPDIR file nothing reads and the
	// rejection stayed invisible; stdlib log is the sink launchd captures.
	ginkgo.It("writes the rejection to the stdlib log sink and never the token", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer server.Close()

		var buf bytes.Buffer
		previous := log.Writer()
		log.SetOutput(&buf)
		defer log.SetOutput(previous)

		gomega.Expect(registerChildToken(context.Background(), server.URL, "child-1", "tok-a")).To(gomega.Succeed())

		line := buf.String()
		gomega.Expect(line).To(gomega.ContainSubstring("child token registration rejected: status=503 session=child-1"))
		gomega.Expect(line).To(gomega.MatchRegexp(`^\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2} child token registration rejected`))
		gomega.Expect(line).To(gomega.MatchRegexp(`status=503 session=child-1`))
		gomega.Expect(line).NotTo(gomega.ContainSubstring("tok-a"))
		gomega.Expect(line).NotTo(gomega.ContainSubstring("token="))
		gomega.Expect(line).NotTo(gomega.MatchRegexp(`[0-9a-f]{64}`))
	})
})
