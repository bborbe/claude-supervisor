// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/a2a"
)

// gateTestWorker is the real HTTP worker the poll talks to. It serves the
// worker's `interactive` wire shape: GET /permission lists pending items with a
// `tool_name` tag, POST /permission accepts `{id, allow, message}`.
type gateTestWorker struct {
	server *httptest.Server

	mu       sync.Mutex
	items    []GatePermissionItem
	posts    []gateAnswer
	authSeen []string
	getCode  int
	postCode int
}

func newGateTestWorker(items ...GatePermissionItem) *gateTestWorker {
	worker := &gateTestWorker{items: items, getCode: http.StatusOK, postCode: http.StatusOK}
	worker.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/permission" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		worker.mu.Lock()
		defer worker.mu.Unlock()
		worker.authSeen = append(worker.authSeen, r.Header.Get("authorization"))
		w.Header().Set("content-type", "application/json")
		switch r.Method {
		case http.MethodGet:
			w.WriteHeader(worker.getCode)
			_ = json.NewEncoder(w).Encode(worker.items)
		case http.MethodPost:
			var answer gateAnswer
			_ = json.NewDecoder(r.Body).Decode(&answer)
			// A non-2xx answer was not accepted, so it is not recorded as one.
			if worker.postCode >= 200 && worker.postCode < 300 {
				worker.posts = append(worker.posts, answer)
			}
			w.WriteHeader(worker.postCode)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	return worker
}

func (w *gateTestWorker) close() { w.server.Close() }

func (w *gateTestWorker) agent(id string) *a2a.Agent {
	return &a2a.Agent{
		AgentID: id,
		A2AURL:  w.server.URL + "/a2a",
		Token:   "worker-token",
		State:   "running",
	}
}

func (w *gateTestWorker) answered() []gateAnswer {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]gateAnswer(nil), w.posts...)
}

var _ = ginkgo.Describe("GateAnswerPoll", func() {
	var (
		ctx         context.Context
		scripts     *fakeScriptRunner
		manager     *a2a.Manager
		poll        *GateAnswerPoll
		logBuffer   *bytes.Buffer
		originalLog io.Writer
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		scripts = &fakeScriptRunner{results: map[string]ScriptResult{
			permissionTierTestScript: managerTierProbe(),
		}}
		manager = a2a.NewManager(nil, nil, a2a.Config{
			GateAnswerAllowlist: []string{"Write"},
		})
		poll = NewGateAnswerPoll(manager, PermissionTierGuard{
			Scripts:              scripts,
			PermissionTierScript: permissionTierTestScript,
		})
		logBuffer = &bytes.Buffer{}
		originalLog = log.Writer()
		log.SetOutput(logBuffer)
	})

	ginkgo.AfterEach(func() {
		log.SetOutput(originalLog)
	})

	useRoster := func(agents ...*a2a.Agent) {
		poll.listAgents = func() []*a2a.Agent { return agents }
	}

	// (a) allowlisted + manager tier → allow:true, logged with provenance, and
	// the probe received the item's own input on stdin via `--input -`.
	ginkgo.It("allows an allowlisted manager-tier item", func() {
		worker := newGateTestWorker(GatePermissionItem{
			ID:           "p1",
			ToolName:     "Write",
			InputPreview: `{"file_path":"/x"}`,
		})
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)

		gomega.Expect(worker.answered()).To(gomega.Equal([]gateAnswer{{
			ID:      "p1",
			Allow:   true,
			Message: "allowlisted by claude-wrapper",
		}}))
		gomega.Expect(worker.authSeen).To(gomega.ContainElement("Bearer worker-token"))
		gomega.Expect(scripts.calls).To(gomega.ContainElement(
			[]string{openPython, permissionTierTestScript, "--tool", "Write", "--input", "-"},
		))
		gomega.Expect(scripts.stdin).To(gomega.ContainElement(`{"file_path":"/x"}`))
		gomega.Expect(logBuffer.String()).To(gomega.ContainSubstring(
			"gate-answered item=p1 daemon=claude-wrapper-" + strconv.Itoa(os.Getpid()) +
				" tool=Write allow=true",
		))
	})

	// (b) off the allowlist + manager tier → allow:false, so a real deny is
	// distinguishable from the worker's own fail-closed expiry.
	ginkgo.It("denies a non-allowlisted manager-tier item", func() {
		worker := newGateTestWorker(GatePermissionItem{
			ID:           "p2",
			ToolName:     "NotebookEdit",
			InputPreview: `{"notebook_path":"/x.ipynb"}`,
		})
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)

		gomega.Expect(worker.answered()).To(gomega.Equal([]gateAnswer{{
			ID:      "p2",
			Allow:   false,
			Message: "not on the claude-wrapper gate allowlist",
		}}))
		gomega.Expect(logBuffer.String()).To(gomega.ContainSubstring(
			"gate-answered item=p2 daemon=claude-wrapper-" + strconv.Itoa(os.Getpid()) +
				" tool=NotebookEdit allow=false",
		))
	})

	// (c) operator tier → no POST; the item stays pending. The probe still
	// received the item's input, so this is a real classification and not a
	// tool-name-only call.
	ginkgo.It("leaves an operator-tier item pending", func() {
		scripts.results[permissionTierTestScript] = operatorTierProbe()
		worker := newGateTestWorker(GatePermissionItem{
			ID:           "p3",
			ToolName:     "NotebookEdit",
			InputPreview: `{"notebook_path":"/x.ipynb"}`,
		})
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)

		gomega.Expect(worker.answered()).To(gomega.BeEmpty())
		gomega.Expect(scripts.calls).To(gomega.ContainElement(
			[]string{openPython, permissionTierTestScript, "--tool", "NotebookEdit", "--input", "-"},
		))
		gomega.Expect(scripts.stdin).To(gomega.ContainElement(`{"notebook_path":"/x.ipynb"}`))
	})

	// (d) a worker whose server is gone is skipped without panicking.
	ginkgo.It("skips a worker whose server is gone", func() {
		worker := newGateTestWorker()
		agent := worker.agent("a1")
		worker.close()
		useRoster(agent)

		gomega.Expect(func() { poll.pollOnce(ctx) }).NotTo(gomega.Panic())
		gomega.Expect(logBuffer.String()).To(gomega.ContainSubstring("failed"))
	})

	// (f) an input preview that is not a JSON object cannot be classified, so
	// nothing is posted even when the tool is allowlisted and the tier is safe.
	ginkgo.DescribeTable("leaves an unclassifiable input pending",
		func(preview string) {
			worker := newGateTestWorker(GatePermissionItem{
				ID:           "p4",
				ToolName:     "Write",
				InputPreview: preview,
			})
			defer worker.close()
			useRoster(worker.agent("a1"))

			poll.pollOnce(ctx)

			gomega.Expect(worker.answered()).To(gomega.BeEmpty())
		},
		ginkgo.Entry("empty preview", ""),
		ginkgo.Entry("truncated JSON", `{"file_path":`),
		ginkgo.Entry("non-object JSON", `"just a string"`),
		ginkgo.Entry("null JSON", `null`),
	)

	// Run exits on context cancellation rather than waiting for the next tick.
	ginkgo.It("stops when the context is cancelled", func() {
		cancelled, cancel := context.WithCancel(context.Background())
		cancel()
		gomega.Expect(poll.Run(cancelled)).To(gomega.Succeed())
	})

	// With no roster accessor there is nothing to poll.
	ginkgo.It("does nothing when no roster is wired", func() {
		poll.listAgents = nil
		gomega.Expect(func() { poll.pollOnce(ctx) }).NotTo(gomega.Panic())
	})

	// A cancellation observed between agents stops the pass before any request.
	ginkgo.It("stops a pass when the context is cancelled mid-loop", func() {
		cancelled, cancel := context.WithCancel(context.Background())
		cancel()
		worker := newGateTestWorker(GatePermissionItem{
			ID: "p6", ToolName: "Write", InputPreview: `{"file_path":"/x"}`,
		})
		defer worker.close()
		poll.pollAgents(cancelled, []*a2a.Agent{worker.agent("a1")})
		gomega.Expect(worker.authSeen).To(gomega.BeEmpty())
	})

	// A worker URL that does not parse is skipped, never requested.
	ginkgo.It("skips an agent whose A2A URL does not parse", func() {
		useRoster(&a2a.Agent{AgentID: "a1", A2AURL: "not a url", State: "running"})
		gomega.Expect(func() { poll.pollOnce(ctx) }).NotTo(gomega.Panic())
		gomega.Expect(logBuffer.String()).To(gomega.ContainSubstring("not a parseable URL"))
	})

	ginkgo.DescribeTable("posts nothing when the worker route fails",
		func(mutate func(*gateTestWorker)) {
			worker := newGateTestWorker(GatePermissionItem{
				ID: "p7", ToolName: "Write", InputPreview: `{"file_path":"/x"}`,
			})
			defer worker.close()
			mutate(worker)
			useRoster(worker.agent("a1"))

			poll.pollOnce(ctx)

			gomega.Expect(worker.answered()).To(gomega.BeEmpty())
			gomega.Expect(logBuffer.String()).To(gomega.ContainSubstring("failed"))
		},
		ginkgo.Entry("GET answers a non-2xx", func(w *gateTestWorker) {
			w.getCode = http.StatusInternalServerError
		}),
		ginkgo.Entry("POST answers a non-2xx", func(w *gateTestWorker) {
			w.postCode = http.StatusInternalServerError
		}),
	)

	// A GET body that is not the expected JSON is skipped, not classified.
	ginkgo.It("skips a worker whose GET body does not decode", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("not json"))
		}))
		defer server.Close()
		useRoster(&a2a.Agent{
			AgentID: "a1", A2AURL: server.URL + "/a2a", State: "running",
		})

		poll.pollOnce(ctx)

		gomega.Expect(logBuffer.String()).To(gomega.ContainSubstring("decode"))
	})

	// With no manager there is no allowlist, so every non-operator item is denied.
	ginkgo.It("denies when no manager carries an allowlist", func() {
		poll.manager = nil
		worker := newGateTestWorker(GatePermissionItem{
			ID: "p8", ToolName: "Write", InputPreview: `{"file_path":"/x"}`,
		})
		defer worker.close()
		useRoster(worker.agent("a1"))

		poll.pollOnce(ctx)

		gomega.Expect(worker.answered()).To(gomega.Equal([]gateAnswer{{
			ID: "p8", Allow: false, Message: "not on the claude-wrapper gate allowlist",
		}}))
	})

	// A stopped worker is not polled at all.
	ginkgo.It("skips a stopped worker", func() {
		worker := newGateTestWorker(GatePermissionItem{
			ID: "p5", ToolName: "Write", InputPreview: `{"file_path":"/x"}`,
		})
		defer worker.close()
		agent := worker.agent("a1")
		agent.State = "stopped"
		useRoster(agent)

		poll.pollOnce(ctx)

		gomega.Expect(worker.answered()).To(gomega.BeEmpty())
		gomega.Expect(worker.authSeen).To(gomega.BeEmpty())
	})
})
