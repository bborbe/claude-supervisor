// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler_test

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/handler"
)

const (
	contractTabID     = "11111111-2222-4333-8444-555555555555"
	contractUnknownID = "44444444-2222-4333-8444-555555555555"
)

// contractSession is one real session behind the real route, headless or tab.
type contractSession struct {
	id string
	// serve sends one request to the inbox route.
	serve func(method string, id string, body string) *httptest.ResponseRecorder
	// block makes the session unable to take an item, unblock ends that.
	block   func()
	unblock func()
	// received is every message the session got.
	received func() []string
	// closeTurn ends the turn that contains the message.
	closeTurn func()
	sweep     func()
}

func serveInbox(sup pkg.Supervisor, tabs pkg.TabInbox) func(string, string, string) *httptest.ResponseRecorder {
	srv := handler.Session(sup, nil, pkg.NewSessionLocks(), handler.SessionExtras{TabInbox: tabs})
	return func(method string, id string, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/1.0/sessions/"+id+"/inbox", strings.NewReader(body))
		srv.ServeHTTP(rec, req)
		return rec
	}
}

// newHeadlessContractSession runs a shell script as the child. It answers every
// line with a result; a line with HOLD keeps its turn open until the gate exists.
func newHeadlessContractSession() *contractSession {
	ctx := context.Background()
	dir, err := os.MkdirTemp("", "inbox-contract-*")
	Expect(err).NotTo(HaveOccurred())
	gate, lines, script := filepath.Join(dir, "gate"), filepath.Join(dir, "lines"), filepath.Join(dir, "child.sh")
	Expect(os.WriteFile(script, []byte(`#!/bin/sh
printf '%s\n' '{"type":"system","subtype":"init","model":"m","permissionMode":"auto"}'
while IFS= read -r line; do
  printf '%s\n' "$line" >> '`+lines+`'
  case "$line" in *HOLD*) while [ ! -e '`+gate+`' ]; do sleep 0.02; done ;; esac
  printf '%s\n' '{"type":"result","subtype":"success"}'
done
`), 0o700)).To(Succeed())
	sup := pkg.NewSupervisorWithPolicy(
		ctx, script, libtime.NewCurrentDateTime(), "http://localhost:0",
		pkg.NewSessionStore(filepath.Join(dir, "sessions")), pkg.SupervisorPolicy{},
	)
	// A manager, because a worker is stopped at its turn's end.
	session, err := sup.Spawn(ctx, pkg.SpawnOptions{Cwd: dir, Role: "manager"})
	Expect(err).NotTo(HaveOccurred())
	state := func() pkg.State {
		current, err := sup.Get(ctx, session.ID)
		Expect(err).NotTo(HaveOccurred())
		return current.State
	}
	DeferCleanup(func() {
		_ = sup.Stop(ctx, session.ID)
		Eventually(state, "10s", "20ms").Should(Equal(pkg.StateExited))
		_ = os.RemoveAll(dir)
	})
	return &contractSession{
		id:    session.ID,
		serve: serveInbox(sup, nil),
		block: func() {
			Expect(sup.Send(ctx, session.ID, "HOLD")).To(Succeed())
			Eventually(func() ([]byte, error) { return os.ReadFile(lines) }, "10s", "20ms").
				Should(ContainSubstring("HOLD"))
		},
		unblock: func() { Expect(os.WriteFile(gate, nil, 0o600)).To(Succeed()) },
		received: func() []string {
			content, err := os.ReadFile(lines)
			Expect(err).NotTo(HaveOccurred())
			var texts []string
			for line := range strings.Lines(string(content)) {
				var turn struct {
					Message struct {
						Content []struct {
							Text string `json:"text"`
						} `json:"content"`
					} `json:"message"`
				}
				Expect(json.Unmarshal([]byte(line), &turn)).To(Succeed())
				if text := turn.Message.Content[0].Text; text != "HOLD" {
					texts = append(texts, text)
				}
			}
			return texts
		},
		closeTurn: func() {},
		sweep:     func() { sup.SweepInbox(ctx) },
	}
}

// contractTab is a tab whose person has a draft in the input box while it is
// blocked. It records what is submitted, the way Claude Code does.
type contractTab struct {
	mutex      sync.Mutex
	transcript string
	box        string
	submitted  []string
}

func (c *contractTab) Live(context.Context) ([]pkg.RegistryEntry, error) {
	return []pkg.RegistryEntry{{PID: 1, SessionID: contractTabID, Entrypoint: "cli", Status: "idle"}}, nil
}

func (c *contractTab) Resolve(context.Context, string) (pkg.TabTerminal, error) { return c, nil }

func (c *contractTab) Screen(context.Context) (string, error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return "output\n❯ " + c.box + "\n──────────\n  model\n", nil
}

func (c *contractTab) Type(ctx context.Context, text string) error {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if text != "\r" {
		c.box += text
		return nil
	}
	c.submitted = append(c.submitted, c.box)
	entry := fmt.Sprintf(`{"type":"user","timestamp":"2026-12-29T10:00:01Z","message":{"content":%q}}`, c.box)
	c.box = ""
	return c.record(ctx, entry)
}

func (c *contractTab) record(ctx context.Context, entry string) error {
	file, err := os.OpenFile(c.transcript, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return errors.Wrap(ctx, err, "open transcript failed")
	}
	defer file.Close()
	_, err = file.WriteString(entry + "\n")
	return err
}

func (c *contractTab) setBox(text string) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.box = text
}

func newTabContractSession() *contractSession {
	dir, err := os.MkdirTemp("", "inbox-contract-*")
	Expect(err).NotTo(HaveOccurred())
	projects := filepath.Join(dir, "projects")
	Expect(os.MkdirAll(filepath.Join(projects, "-work"), 0o700)).To(Succeed())
	tab := &contractTab{transcript: filepath.Join(projects, "-work", contractTabID+".jsonl")}
	ctx, cancel := context.WithCancel(context.Background())
	// The transcript entries below carry fixed times, and settled items expire.
	clock := libtime.NewCurrentDateTime()
	clock.SetNow(libtime.DateTime(time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)))
	inbox := pkg.NewTabInbox(
		ctx, pkg.NewTabInboxStore(filepath.Join(dir, "tab-inbox")), tab, tab,
		pkg.NewTabTranscripts(projects), pkg.NewSessionLocks(), clock,
		pkg.TabInboxTiming{Gone: time.Hour},
	)
	DeferCleanup(func() {
		cancel()
		_ = os.RemoveAll(dir)
	})
	return &contractSession{
		id:      contractTabID,
		serve:   serveInbox(&fakeSupervisor{inboxErr: pkg.ErrSessionNotFound}, inbox),
		block:   func() { tab.setBox("a draft") },
		unblock: func() { tab.setBox("") },
		received: func() []string {
			tab.mutex.Lock()
			defer tab.mutex.Unlock()
			return slices.Clone(tab.submitted)
		},
		closeTurn: func() {
			Expect(tab.record(ctx, `{"type":"system","subtype":"turn_duration","timestamp":"2026-12-29T10:05:00Z"}`)).
				To(Succeed())
		},
		sweep: func() { inbox.Sweep(ctx) },
	}
}

func contractItem(rec *httptest.ResponseRecorder) (map[string]any, bool) {
	var reply map[string]any
	Expect(json.Unmarshal(rec.Body.Bytes(), &reply)).To(Succeed())
	Expect(reply).To(HaveLen(2))
	deduplicated, ok := reply["deduplicated"].(bool)
	Expect(ok).To(BeTrue())
	item, ok := reply["item"].(map[string]any)
	Expect(ok).To(BeTrue())
	return item, deduplicated
}

// The whole point of the tab inbox: a caller cannot tell the two apart. Every
// case below runs against a real supervisor child and against a tab.
var _ = Describe("inbox contract", func() {
	kinds := map[string]func() *contractSession{
		"a headless child": newHeadlessContractSession,
		"a tab session":    newTabContractSession,
	}
	cases := []struct {
		name string
		// bodies are posted in order while the session is blocked; the expectation
		// is about the last one.
		bodies       []string
		status       int
		kind         string
		deduplicated bool
		items        int
	}{
		{name: "a message", bodies: []string{`{"text":"hello"}`}, status: 202, kind: "message", items: 1},
		{name: "a message of several lines", bodies: []string{`{"text":"one\n\n  two"}`},
			status: 202, kind: "message", items: 1},
		{name: "a slash command", bodies: []string{`{"text":"/compact"}`}, status: 202, kind: "slash-command", items: 1},
		{name: "the same message twice", bodies: []string{`{"text":"hello"}`, `{"text":"hello"}`},
			status: 202, kind: "message", items: 2},
		{name: "the same slash command twice", bodies: []string{`{"text":"/compact"}`, `{"text":"/compact"}`},
			status: 202, kind: "slash-command", deduplicated: true, items: 1},
		{name: "the same answer twice",
			bodies: []string{`{"text":"yes","answer_id":"a"}`, `{"text":"yes","answer_id":"a"}`},
			status: 202, kind: "message", deduplicated: true, items: 1},
		{name: "no text", bodies: []string{`{"text":"  "}`}, status: 400},
		{name: "no JSON", bodies: []string{`{`}, status: 400},
		{name: "a negative expiry", bodies: []string{`{"text":"hello","expires_in_seconds":-1}`}, status: 400},
		{name: "a slash command off the allowlist", bodies: []string{`{"text":"/exit"}`}, status: 400},
		{name: "one item too many", bodies: slices.Repeat([]string{`{"text":"hello"}`}, pkg.InboxMaxPending+1),
			status: 429, items: pkg.InboxMaxPending},
	}
	for kind, create := range kinds {
		Describe("for "+kind, func() {
			var session *contractSession

			BeforeEach(func() {
				session = create()
				session.block()
			})

			list := func() []map[string]any {
				rec := session.serve(http.MethodGet, session.id, "")
				Expect(rec.Code).To(Equal(http.StatusOK))
				var reply struct {
					Items []map[string]any `json:"items"`
				}
				Expect(json.Unmarshal(rec.Body.Bytes(), &reply)).To(Succeed())
				Expect(reply.Items).NotTo(BeNil())
				return reply.Items
			}

			for _, testCase := range cases {
				It("answers "+testCase.name, func() {
					var rec *httptest.ResponseRecorder
					for _, body := range testCase.bodies {
						rec = session.serve(http.MethodPost, session.id, body)
					}
					Expect(rec.Code).To(Equal(testCase.status), rec.Body.String())
					Expect(list()).To(HaveLen(testCase.items))
					if testCase.status != http.StatusAccepted {
						return
					}
					item, deduplicated := contractItem(rec)
					Expect(deduplicated).To(Equal(testCase.deduplicated))
					Expect(item).To(HaveKeyWithValue("state", "accepted"))
					Expect(item).To(HaveKeyWithValue("kind", testCase.kind))
					for _, field := range []string{"id", "text", "accepted_at", "expires_at"} {
						Expect(item).To(HaveKey(field))
					}
					Expect(item).NotTo(HaveKey("delivered_at"))
					Expect(item).NotTo(HaveKey("closed_at"))
					Expect(session.received()).To(BeEmpty())
				})
			}

			It("delivers what it accepted once the session can take it, in order", func() {
				first, _ := contractItem(session.serve(http.MethodPost, session.id, `{"text":"first"}`))
				second, _ := contractItem(session.serve(http.MethodPost, session.id, `{"text":"second"}`))
				state := func(id any) func() any {
					return func() any {
						session.sweep()
						for _, item := range list() {
							if item["id"] == id {
								return item["state"]
							}
						}
						return nil
					}
				}
				session.unblock()
				Eventually(state(second["id"]), "10s", "20ms").Should(BeElementOf("delivered", "ran"))
				session.closeTurn()
				Eventually(state(first["id"]), "10s", "20ms").Should(Equal("ran"))
				Eventually(state(second["id"]), "10s", "20ms").Should(Equal("ran"))
				Expect(session.received()).To(Equal([]string{"first", "second"}))
				for _, item := range list() {
					Expect(item).To(HaveKey("delivered_at"))
					Expect(item).To(HaveKey("closed_at"))
				}
			})

			It("answers 404 for a session nobody holds, and 405 for another method", func() {
				Expect(session.serve(http.MethodPost, contractUnknownID, `{"text":"hello"}`).Code).
					To(Equal(http.StatusNotFound))
				Expect(session.serve(http.MethodGet, contractUnknownID, "").Code).To(Equal(http.StatusNotFound))
				Expect(session.serve(http.MethodDelete, session.id, "").Code).To(Equal(http.StatusMethodNotAllowed))
			})
		})
	}

	It("refuses a control character for a tab with a message that says why", func() {
		session := newTabContractSession()
		rec := session.serve(http.MethodPost, session.id, `{"text":"one\u001btwo"}`)
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
		Expect(rec.Body.String()).To(ContainSubstring("control characters"))
	})
})

// fakeTabInbox records that the route asked it.
type fakeTabInbox struct {
	asked int
	err   error
	items []pkg.InboxItem
}

func (f *fakeTabInbox) Enqueue(_ context.Context, _ string, request pkg.InboxRequest) (pkg.InboxItem, bool, error) {
	f.asked++
	return pkg.InboxItem{ID: "tab-item", Text: request.Text}, false, f.err
}

func (f *fakeTabInbox) Inbox(context.Context, string) ([]pkg.InboxItem, error) {
	f.asked++
	if f.items != nil {
		return f.items, f.err
	}
	return []pkg.InboxItem{{ID: "tab-item"}}, f.err
}

func (f *fakeTabInbox) Sweep(context.Context) {}

func (f *fakeTabInbox) Drain(time.Duration) {}

var _ = Describe("inbox routing", func() {
	DescribeTable("asks the supervisor first",
		func(supervisorErr error, tabErr error, asked int, post int, get int) {
			tabs := &fakeTabInbox{err: tabErr}
			serve := serveInbox(&fakeSupervisor{inboxErr: supervisorErr}, tabs)
			Expect(serve(http.MethodPost, "abc", `{"text":"hello"}`).Code).To(Equal(post))
			Expect(serve(http.MethodGet, "abc", "").Code).To(Equal(get))
			Expect(tabs.asked).To(Equal(asked))
		},
		Entry("held by the supervisor", nil, pkg.ErrSessionNotFound, 1, 202, 200),
		Entry("exited", pkg.ErrSessionExited, pkg.ErrSessionNotFound, 1, 410, 410),
		Entry("exited and resumed in a tab", pkg.ErrSessionExited, nil, 1, 202, 410),
		Entry("held by the supervisor, but full", pkg.ErrInboxFull, nil, 0, 429, 429),
		Entry("a tab session", pkg.ErrSessionNotFound, nil, 2, 202, 200),
		Entry("neither", pkg.ErrSessionNotFound, pkg.ErrSessionNotFound, 2, 404, 404),
	)

	It("lists the items of a child and of the tab it was resumed in", func() {
		rec := serveInbox(&fakeSupervisor{}, &fakeTabInbox{})(http.MethodGet, "abc", "")
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(ContainSubstring("tab-item"))
	})

	It("lists a child's items even when the tab side cannot be read", func() {
		rec := serveInbox(&fakeSupervisor{inboxItems: []pkg.InboxItem{{ID: "child-item"}}},
			&fakeTabInbox{err: stderrors.New("registry unreadable")})(http.MethodGet, "abc", "")
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(ContainSubstring("child-item"))
	})

	DescribeTable("does not deliver an answer again when the session was resumed as the other kind",
		func(child []pkg.InboxItem, tab []pkg.InboxItem, delivered int) {
			supervisor := &fakeSupervisor{inboxItems: child}
			rec := serveInbox(supervisor, &fakeTabInbox{items: tab})(
				http.MethodPost, "abc", `{"text":"yes","answer_id":"a1"}`)
			Expect(rec.Code).To(Equal(http.StatusAccepted))
			item, repeated := contractItem(rec)
			Expect(repeated).To(Equal(delivered == 0))
			Expect(item["id"] == "old").To(Equal(delivered == 0))
			Expect(supervisor.enqueued).To(HaveLen(delivered))
		},
		Entry("delivered to a child, now a tab",
			[]pkg.InboxItem{{ID: "old", AnswerID: "a1", State: pkg.RanInboxItemState}}, nil, 0),
		Entry("delivered to a tab, now a child",
			nil, []pkg.InboxItem{{ID: "old", AnswerID: "a1", State: pkg.RanInboxItemState}}, 0),
		Entry("never delivered",
			nil, []pkg.InboxItem{{ID: "old", AnswerID: "a1", State: pkg.ExpiredInboxItemState}}, 1),
		Entry("another answer",
			nil, []pkg.InboxItem{{ID: "old", AnswerID: "a2", State: pkg.RanInboxItemState}}, 1),
	)

	It("answers 404 without a tab inbox", func() {
		serve := serveInbox(&fakeSupervisor{inboxErr: pkg.ErrSessionNotFound}, nil)
		Expect(serve(http.MethodPost, "abc", `{"text":"hello"}`).Code).To(Equal(http.StatusNotFound))
	})
})
