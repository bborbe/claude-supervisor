// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	libtime "github.com/bborbe/time"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/handler"
)

// e2eEnv gates the specs in this file: they start a real `claude` child and
// spend real tokens, so they run only when it is set to "1".
const e2eEnv = "CLAUDE_WRAPPER_E2E"

// TestMain lets this test binary stand in for the daemon's own `--mcp-stdio`
// face.
//
// The supervisor points every child's permission tool at os.Executable(), which
// under `go test` is this binary. A real child therefore starts it with
// `--mcp-stdio …`; without this dispatch the binary would reject the flag, the
// child's permission tool would be missing, and the e2e specs would fail for a
// reason that has nothing to do with the inbox. An ordinary test run never
// carries the flag and goes straight to m.Run.
func TestMain(m *testing.M) {
	if server, ok := mcpStdioServer(os.Args[1:]); ok {
		if err := server.Run(context.Background()); err != nil {
			fmt.Fprintf(os.Stderr, "mcp server failed: %v\n", err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

// mcpStdioServer reads the arguments writeMCPConfig hands the child's tool.
func mcpStdioServer(args []string) (*pkg.MCPServer, bool) {
	server := &pkg.MCPServer{In: os.Stdin, Out: os.Stdout, Now: libtime.NewCurrentDateTime()}
	found := false
	for index := 0; index < len(args); index++ {
		value := ""
		if index+1 < len(args) {
			value = args[index+1]
		}
		switch args[index] {
		case "--mcp-stdio":
			found = true
			continue
		case "--mcp-log":
			server.LogPath = value
		case "--wrapper-url":
			server.WrapperURL = value
		case "--session-id":
			server.SessionID = value
		case "--mcp-hold":
			if hold, err := time.ParseDuration(value); err == nil {
				server.Hold = hold
			}
		default:
			continue
		}
		index++
	}
	return server, found
}

// e2eStream collects a child's events off its subscription, so a spec can ask
// what the stream has shown so far without ever falling behind it.
type e2eStream struct {
	mutex   sync.Mutex
	events  []string
	results []string
	closed  bool
}

func (s *e2eStream) collect(replay []pkg.Event, live <-chan pkg.Event) {
	for _, event := range replay {
		s.add(event)
	}
	for event := range live {
		s.add(event)
	}
	s.mutex.Lock()
	s.closed = true
	s.mutex.Unlock()
}

func (s *e2eStream) add(event pkg.Event) {
	encoded, err := json.Marshal(event)
	if err != nil {
		return
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.events = append(s.events, string(encoded))
	if event["type"] == "result" {
		text, _ := event["result"].(string)
		s.results = append(s.results, strings.TrimSpace(text))
	}
}

// sawToolUse reports whether the stream has shown a tool call, which is the
// proof that a tool-using turn is running right now.
func (s *e2eStream) sawToolUse() bool {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	for _, event := range s.events {
		if strings.Contains(event, `"type":"tool_use"`) {
			return true
		}
	}
	return false
}

func (s *e2eStream) resultTexts() []string {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return append([]string{}, s.results...)
}

func (s *e2eStream) ended() bool {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.closed
}

// e2eInboxReply is the POST …/inbox response.
type e2eInboxReply struct {
	Item         pkg.InboxItem `json:"item"`
	Deduplicated bool          `json:"deduplicated"`
}

// e2eHarness is a real supervisor behind the real session routes, with one real
// headless child. It runs no lifecycle job: nothing sweeps, reaps or adopts
// unless a spec calls it.
type e2eHarness struct {
	ctx        context.Context
	supervisor pkg.Supervisor
	server     *httptest.Server
	sessionID  string
	stream     *e2eStream
}

const (
	e2eToolTurn = "Read the file probe.txt in the current directory three times, " +
		"one Read tool call after another and never in parallel, " +
		"then reply with exactly DONE1 and nothing else."
	e2eProbe = "Reply with exactly the single word PROBE2 and nothing else."
)

func e2eSetting(name string, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func newE2EHarness(ctx context.Context) *e2eHarness {
	// Not GinkgoT().TempDir(): the child's exit is recorded off the event loop,
	// and a strict cleanup would fail the spec on a directory still being written.
	stateDir, err := os.MkdirTemp("", "claude-wrapper-e2e-state-*")
	Expect(err).NotTo(HaveOccurred())
	cwd, err := os.MkdirTemp("", "claude-wrapper-e2e-cwd-*")
	Expect(err).NotTo(HaveOccurred())
	Expect(os.WriteFile(filepath.Join(cwd, "probe.txt"), []byte("probe file\n"), 0o600)).To(Succeed())

	locks := pkg.NewSessionLocks()
	server := httptest.NewUnstartedServer(nil)
	// The same constructor main.go uses, with the same lock set the routes get.
	supervisor := pkg.NewSupervisorWithPolicy(
		ctx,
		e2eSetting("CLAUDE_WRAPPER_E2E_CLAUDE_BIN", "claude"),
		libtime.NewCurrentDateTime(),
		"http://"+server.Listener.Addr().String(),
		pkg.NewSessionStore(filepath.Join(stateDir, "sessions")),
		pkg.SupervisorPolicy{},
		pkg.WithSessionLocks(locks),
	)
	mux := http.NewServeMux()
	mux.Handle("/api/1.0/sessions", handler.Sessions(supervisor))
	mux.Handle("/api/1.0/sessions/", handler.Session(supervisor, nil, locks, handler.SessionExtras{}))
	server.Config.Handler = mux
	server.Start()

	h := &e2eHarness{ctx: ctx, supervisor: supervisor, server: server, stream: &e2eStream{}}
	// Registered before the spawn so it runs last: the child is stopped first.
	DeferCleanup(func() {
		server.Close()
		_ = os.RemoveAll(stateDir)
		_ = os.RemoveAll(cwd)
	})

	// The default role, on purpose: only a headless WORKER's turn end reaches the
	// zero-turn retry and the turn-end stop, and both are part of what these specs
	// observe. The permission mode must never park a Read inside the cwd.
	status, body := h.do(http.MethodPost, "/api/1.0/sessions", pkg.SpawnOptions{
		Cwd:            cwd,
		Model:          e2eSetting("CLAUDE_WRAPPER_E2E_MODEL", "claude-haiku-5-5"),
		PermissionMode: e2eSetting("CLAUDE_WRAPPER_E2E_PERMISSION_MODE", "acceptEdits"),
	})
	Expect(status).To(Equal(http.StatusCreated), string(body))
	var session pkg.Session
	Expect(json.Unmarshal(body, &session)).To(Succeed())
	h.sessionID = session.ID
	DeferCleanup(h.stopChild)

	replay, live, cancel, err := supervisor.Subscribe(ctx, h.sessionID)
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(cancel)
	go h.stream.collect(replay, live)

	// No wait for idle here: a stream-json child emits its init event only once
	// its first turn is written, so a freshly spawned child rests in `starting`
	// until a spec sends one. Waiting would never return.
	h.report("child %s spawned in state %s", h.sessionID, h.sessionState())
	return h
}

// stopChild leaves no process behind, whatever state the spec ended in.
func (h *e2eHarness) stopChild() {
	_ = h.supervisor.Stop(h.ctx, h.sessionID)
	Eventually(h.sessionState, "30s", "200ms").Should(Equal(pkg.StateExited))
}

func (h *e2eHarness) report(format string, args ...any) {
	fmt.Fprintf(GinkgoWriter, "E2E "+format+"\n", args...)
}

func (h *e2eHarness) do(method string, path string, payload any) (int, []byte) {
	var reader io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		Expect(err).NotTo(HaveOccurred())
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(h.ctx, method, h.server.URL+path, reader)
	Expect(err).NotTo(HaveOccurred())
	resp, err := h.server.Client().Do(req)
	Expect(err).NotTo(HaveOccurred())
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	Expect(err).NotTo(HaveOccurred())
	return resp.StatusCode, body
}

func (h *e2eHarness) sessionPath(suffix string) string {
	return "/api/1.0/sessions/" + h.sessionID + suffix
}

func (h *e2eHarness) sessionState() pkg.State {
	status, body := h.do(http.MethodGet, h.sessionPath(""), nil)
	if status != http.StatusOK {
		return ""
	}
	var session pkg.Session
	if err := json.Unmarshal(body, &session); err != nil {
		return ""
	}
	return session.State
}

// startToolTurn sends the tool-using turn through the message route and returns
// once the stream proves a tool call is in flight.
func (h *e2eHarness) startToolTurn() {
	status, body := h.do(http.MethodPost, h.sessionPath("/message"), map[string]string{"text": e2eToolTurn})
	Expect(status).To(Equal(http.StatusAccepted), string(body))
	Eventually(h.stream.sawToolUse, "120s", "20ms").Should(BeTrue(), "the turn never used a tool")
	h.report("first tool_use seen; results so far: %q", h.stream.resultTexts())
}

func (h *e2eHarness) enqueue(text string, expiresInSeconds int) e2eInboxReply {
	payload := map[string]any{"text": text}
	if expiresInSeconds > 0 {
		payload["expires_in_seconds"] = expiresInSeconds
	}
	status, body := h.do(http.MethodPost, h.sessionPath("/inbox"), payload)
	Expect(status).To(Equal(http.StatusAccepted), string(body))
	var reply e2eInboxReply
	Expect(json.Unmarshal(body, &reply)).To(Succeed())
	h.report("POST inbox %q -> %s", text, strings.TrimSpace(string(body)))
	return reply
}

func (h *e2eHarness) inbox() []pkg.InboxItem {
	status, body := h.do(http.MethodGet, h.sessionPath("/inbox"), nil)
	Expect(status).To(Equal(http.StatusOK), string(body))
	var listed struct {
		Items []pkg.InboxItem `json:"items"`
	}
	Expect(json.Unmarshal(body, &listed)).To(Succeed())
	return listed.Items
}

func (h *e2eHarness) itemState(id string) func() pkg.InboxItemState {
	return func() pkg.InboxItemState {
		for _, item := range h.inbox() {
			if item.ID == id {
				return item.State
			}
		}
		return ""
	}
}

func (h *e2eHarness) resultCount() int {
	return len(h.stream.resultTexts())
}

var _ = Describe("inbox end to end with a real child", func() {
	var (
		ctx context.Context
		h   *e2eHarness
	)

	BeforeEach(func() {
		if os.Getenv(e2eEnv) != "1" {
			Skip("set " + e2eEnv + "=1 to run the real-child inbox specs")
		}
		ctx = context.Background()
		h = newE2EHarness(ctx)
	})

	It("(a) holds a message until the running tool turn has closed, then runs it as its own turn", func() {
		h.startToolTurn()

		reply := h.enqueue(e2eProbe, 0)
		Expect(reply.Item.State).To(Equal(pkg.AcceptedInboxItemState))
		Expect(reply.Item.Kind).To(Equal(pkg.MessageInboxItemKind))
		state := h.itemState(reply.Item.ID)()
		h.report("GET inbox before the first result: state=%s results=%q", state, h.stream.resultTexts())
		Expect(state).To(Equal(pkg.AcceptedInboxItemState))
		Expect(h.resultCount()).To(BeZero(), "the item must be read as accepted BEFORE the first result")

		Eventually(h.resultCount, "180s", "50ms").Should(BeNumerically(">=", 1))
		h.report("first result: %q", h.stream.resultTexts()[0])
		Expect(h.stream.resultTexts()[0]).To(Equal("DONE1"), "the running turn was disturbed")

		Eventually(h.itemState(reply.Item.ID), "30s", "50ms").
			Should(BeElementOf(pkg.DeliveredInboxItemState, pkg.RanInboxItemState))
		h.report("item after the first result: state=%s", h.itemState(reply.Item.ID)())

		Eventually(h.resultCount, "180s", "50ms").Should(BeNumerically(">=", 2))
		h.report("second result: %q", h.stream.resultTexts()[1])
		Expect(h.stream.resultTexts()[1]).To(Equal("PROBE2"))
		Eventually(h.itemState(reply.Item.ID), "10s", "50ms").Should(Equal(pkg.RanInboxItemState))
		h.report("item at the end: state=%s results=%q", h.itemState(reply.Item.ID)(), h.stream.resultTexts())
	})

	It("(b) runs /reload-plugins after the turn's result, exactly once", func() {
		h.startToolTurn()

		reply := h.enqueue("/reload-plugins", 0)
		Expect(reply.Item.State).To(Equal(pkg.AcceptedInboxItemState))
		Expect(reply.Item.Kind).To(Equal(pkg.SlashCommandInboxItemKind))
		Expect(h.resultCount()).To(BeZero(), "the item must be accepted BEFORE the turn's result")

		Eventually(h.resultCount, "180s", "50ms").Should(BeNumerically(">=", 1))
		h.report("first result: %q", h.stream.resultTexts()[0])
		Expect(h.stream.resultTexts()[0]).To(Equal("DONE1"))

		Eventually(h.resultCount, "120s", "50ms").Should(BeNumerically(">=", 2))
		h.report("second result: %q", h.stream.resultTexts()[1])
		Expect(h.stream.resultTexts()[1]).To(HavePrefix("Reloaded:"))
		Eventually(h.itemState(reply.Item.ID), "10s", "50ms").Should(Equal(pkg.RanInboxItemState))

		// A headless worker with nothing pending is stopped at its turn end, so the
		// stream ends here — unless the zero-turn retry re-sent the command, in
		// which case a second `Reloaded:` result arrives first.
		Eventually(h.stream.ended, "60s", "200ms").Should(BeTrue(), "the worker was not stopped at its turn end")
		reloaded := 0
		for _, text := range h.stream.resultTexts() {
			if strings.HasPrefix(text, "Reloaded:") {
				reloaded++
			}
		}
		h.report("all results: %q (Reloaded: x%d) item=%s",
			h.stream.resultTexts(), reloaded, h.itemState(reply.Item.ID)())
		Expect(reloaded).To(Equal(1), "the slash command was re-sent")
		Expect(h.resultCount()).To(Equal(2))
	})

	It("(c) collapses the same slash command and keeps a different one", func() {
		h.startToolTurn()

		first := h.enqueue("/mcp reconnect a", 0)
		again := h.enqueue("/mcp reconnect a", 0)
		other := h.enqueue("/mcp reconnect b", 0)

		Expect(first.Deduplicated).To(BeFalse())
		Expect(again.Deduplicated).To(BeTrue())
		Expect(again.Item.ID).To(Equal(first.Item.ID))
		Expect(other.Deduplicated).To(BeFalse())
		Expect(other.Item.ID).NotTo(Equal(first.Item.ID))
		items := h.inbox()
		h.report("inbox while busy: %d item(s), results so far %q", len(items), h.stream.resultTexts())
		Expect(items).To(HaveLen(2))
	})

	It("(d) expires an item that waited past its deadline and never writes it", func() {
		h.startToolTurn()

		reply := h.enqueue("Reply with exactly the single word EXPIRED3 and nothing else.", 1)
		Expect(reply.Item.State).To(Equal(pkg.AcceptedInboxItemState))

		Eventually(func() pkg.InboxItemState {
			h.supervisor.SweepInbox(ctx)
			return h.itemState(reply.Item.ID)()
		}, "20s", "250ms").Should(Equal(pkg.ExpiredInboxItemState))
		h.report("item after the sweep: state=%s results so far %q",
			h.itemState(reply.Item.ID)(), h.stream.resultTexts())

		// With nothing pending the worker is stopped at its turn end; a turn for the
		// expired item would show up as a second result before that.
		Eventually(h.stream.ended, "240s", "200ms").Should(BeTrue())
		h.report("all results: %q", h.stream.resultTexts())
		Expect(h.resultCount()).To(Equal(1))
		Expect(h.stream.resultTexts()[0]).To(Equal("DONE1"))
		Expect(h.itemState(reply.Item.ID)()).To(Equal(pkg.ExpiredInboxItemState))
	})

	It("(e) settles an accepted item as session-ended when the child is killed", func() {
		h.startToolTurn()

		reply := h.enqueue(e2eProbe, 0)
		Expect(reply.Item.State).To(Equal(pkg.AcceptedInboxItemState))

		status, body := h.do(http.MethodDelete, h.sessionPath(""), nil)
		Expect(status).To(Equal(http.StatusNoContent), string(body))

		Eventually(h.itemState(reply.Item.ID), "30s", "100ms").Should(Equal(pkg.SessionEndedInboxItemState))
		h.report("item after the kill: state=%s session=%s", h.itemState(reply.Item.ID)(), h.sessionState())
	})
})
