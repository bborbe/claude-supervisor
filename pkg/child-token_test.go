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
	"time"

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

	// ⚠️ One attempt was the defect. The controller's startup gate answers 503 on
	// every path but /healthz and /metrics until it opens, so a registration that
	// lands inside a restart was refused — and the refusal was returned as nil,
	// leaving the token unbound for the session's whole life: every observed write
	// for it 403, the exited write refused with it.
	//
	// The attempt count is asserted at the RECEIVER (the server), never from the
	// code's own log line: a one-attempt implementation that printed "after 3
	// attempts" would pass a log-based check.
	ginkgo.It("retries a refused registration and succeeds when the controller recovers", func() {
		attempts := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			attempts++
			if attempts < childTokenRegistrationAttempts {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		gomega.Expect(registerChildToken(context.Background(), server.URL, "child-1", "tok-a")).
			To(gomega.Succeed())
		gomega.Expect(attempts).To(gomega.Equal(childTokenRegistrationAttempts))
	})

	// The measured worst controller startup gate on 2026-12-14 was 18.253 s
	// (controller pid 60069, 19:31:09.676 → 19:31:27.929 UTC). The old 10 s
	// ceiling expired before the gate opened and orphaned session 4d313c52.
	// The startup gate answers 503 immediately, so the retry window is the
	// backoff budget between attempts — not attempts × timeout — and must be
	// at least twice the measured worst gate.
	ginkgo.It("outlasts the measured worst controller startup gate", func() {
		const measuredWorstStartupGate = 18253 * time.Millisecond
		const oldCeilingAttempts = 3
		const attemptsRefused = 6 // past the old ceiling of 3

		wallClockBudget := time.Duration(childTokenRegistrationAttempts-1) * childTokenRegistrationBackoff
		gomega.Expect(wallClockBudget).To(gomega.BeNumerically(">=", 2*measuredWorstStartupGate))
		gomega.Expect(childTokenRegistrationAttempts).To(gomega.BeNumerically(">", oldCeilingAttempts))
		gomega.Expect(attemptsRefused).To(gomega.BeNumerically(">", oldCeilingAttempts))

		attempts := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			attempts++
			if attempts <= attemptsRefused {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		gomega.Expect(registerChildToken(context.Background(), server.URL, "child-1", "tok-a")).
			To(gomega.Succeed())
		gomega.Expect(attempts).To(gomega.Equal(attemptsRefused + 1))
	})

	// The retry-success line is the positive signal an in-gate spawn leaves in
	// the wrapper's stderr log, so it must go through stdlib log, not glog.
	ginkgo.It("writes a retried registration success to the stdlib log sink", func() {
		attempts := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			attempts++
			if attempts == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		var buf bytes.Buffer
		previous := log.Writer()
		log.SetOutput(&buf)
		defer log.SetOutput(previous)

		gomega.Expect(registerChildToken(context.Background(), server.URL, "child-1", "tok-a")).
			To(gomega.Succeed())
		gomega.Expect(buf.String()).To(gomega.ContainSubstring("child token registered on attempt 2: session=child-1"))
	})

	// A failure is still not a spawn failure — the child is already running — but
	// it is RETURNED now, so the caller can see it instead of the operator
	// discovering it later as a refusal storm.
	ginkgo.It("returns the failure after every attempt is refused", func() {
		attempts := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			attempts++
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer server.Close()

		err := registerChildToken(context.Background(), server.URL, "child-1", "tok-a")

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("child token registration failed after 80 attempts"))
		gomega.Expect(attempts).To(gomega.Equal(childTokenRegistrationAttempts))
	})

	// The failure must reach the operator's log. glog's default sink is
	// os.TempDir(), so a V(0) line landed in a $TMPDIR file nothing reads and the
	// failure stayed invisible; stdlib log is the sink launchd captures.
	ginkgo.It("writes the final failure to the stdlib log sink and never the token", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer server.Close()

		var buf bytes.Buffer
		previous := log.Writer()
		log.SetOutput(&buf)
		defer log.SetOutput(previous)

		gomega.Expect(registerChildToken(context.Background(), server.URL, "child-1", "tok-a")).
			To(gomega.HaveOccurred())

		line := buf.String()
		gomega.Expect(line).To(gomega.ContainSubstring("child token registration failed after 80 attempts: status=503 session=child-1"))
		gomega.Expect(line).To(gomega.MatchRegexp(`^\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2} child token registration failed after 80 attempts`))
		gomega.Expect(line).NotTo(gomega.ContainSubstring("tok-a"))
		gomega.Expect(line).NotTo(gomega.ContainSubstring("token="))
		gomega.Expect(line).NotTo(gomega.MatchRegexp(`[0-9a-f]{64}`))
	})

	// ⚠️ The first record post races the registration and is refused 403 `no
	// token matched session` when it wins the race (measured: the first post
	// lands ~19 ms after spawn). childTokenEnv starts the registration off the
	// spawn path and returns a channel closed when it completes; the record
	// poster must wait on it before its first post.
	ginkgo.It("holds the record poster until the child token registration completes", func() {
		requested := make(chan struct{})
		release := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			select {
			case <-requested:
			default:
				close(requested)
			}
			<-release
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		s := &supervisor{attentionURL: server.URL}
		_, token, registered := s.childTokenEnv(context.Background(), "abc", nil)
		gomega.Expect(token).NotTo(gomega.BeEmpty())
		gomega.Expect(registered).NotTo(gomega.BeNil())

		writer := &recordingSessionRecordWriter{seen: make(chan struct{}, 4)}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		c := &child{
			id:              "abc",
			ctx:             ctx,
			session:         Session{ID: "abc", State: StateGenerating},
			recordWriter:    writer,
			recordToken:     token,
			recordQueue:     make(chan ObservedRecord, 1),
			tokenRegistered: registered,
		}

		done := make(chan struct{})
		go func() { defer close(done); c.runRecordPoster() }()
		c.publishRecord()

		gomega.Eventually(requested).Should(gomega.BeClosed())
		gomega.Consistently(func() int { return len(writer.snapshot()) }, 150*time.Millisecond).
			Should(gomega.Equal(0))

		close(release)
		gomega.Eventually(func() int { return len(writer.snapshot()) }).Should(gomega.Equal(1))

		cancel()
		gomega.Eventually(done).Should(gomega.BeClosed())
	})
})
