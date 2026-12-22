// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

var _ = ginkgo.Describe("VaultAPITaskSource", func() {
	var (
		ctx      context.Context
		server   *httptest.Server
		requests []string
		status   int
		payload  string
		source   *VaultAPITaskSource
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		requests = nil
		status = http.StatusOK
		payload = `{}`
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.URL.Path+"?"+r.URL.RawQuery)
			w.WriteHeader(status)
			_, _ = w.Write([]byte(payload))
		}))
		source = &VaultAPITaskSource{
			Client: HTTPVaultAPIClient{BaseURL: server.URL + "/api/v1"},
		}
	})

	ginkgo.AfterEach(func() {
		server.Close()
	})

	ginkgo.Describe("TaskByID", func() {
		const body = "---\n---\n\n# Progress\n- [x] one\n- [ ] two\n"

		ginkgo.It("builds the task from the typed shallow row and the body alone", func() {
			payload = `{"frontmatter":{"role":"human","status":"completed","claude_session_id":"other","defer_date":"1999-01-01T00:00:00Z"},"body":"---\n---\n\n# Progress\n- [x] one\n- [ ] two\n"}`
			shallow := sweepgate.Task{
				ID:        "t1",
				Name:      "Alpha",
				Status:    "in_progress",
				Phase:     "execution",
				Role:      "agent",
				Mode:      "headless",
				Session:   "sid-1",
				Goals:     []string{"Goal A"},
				BlockedBy: []string{"Blocker A"},
				DeferDate: "2026-12-31T00:00:00Z",
				Mtime:     time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC),
			}

			task, found, err := source.TaskByID(ctx, "/vaults/private-personal", shallow)

			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(found).To(gomega.BeTrue())
			// The record endpoint's frontmatter map disagrees with the typed row on
			// every field it carries; the typed row wins.
			gomega.Expect(task.Status).To(gomega.Equal("in_progress"))
			gomega.Expect(task.Role).To(gomega.Equal("agent"))
			gomega.Expect(task.Session).To(gomega.Equal("sid-1"))
			gomega.Expect(task.DeferDate).To(gomega.Equal("2026-12-31T00:00:00Z"))
			gomega.Expect(task.Name).To(gomega.Equal("Alpha"))
			gomega.Expect(task.Mtime).To(gomega.Equal(shallow.Mtime))
			// The body-derived fields come from the body the client served.
			gomega.Expect(task.ProgressHash).To(gomega.Equal(sweepgate.ProgressHash(body)))
			gomega.Expect(task.Met).To(gomega.Equal(sweepgate.CheckboxCount(body, "")))
			gomega.Expect(task.BodyDerived).To(gomega.BeTrue())
			gomega.Expect(requests).To(gomega.Equal([]string{
				"/api/v1/tasks/t1?vault=private-personal",
			}))
		})

		ginkgo.It("returns the client error rather than an empty task", func() {
			status = http.StatusInternalServerError
			payload = `{"error":"boom"}`

			_, found, err := source.TaskByID(ctx, "/vaults/private-personal", sweepgate.Task{ID: "t1"})

			gomega.Expect(err).NotTo(gomega.BeNil())
			gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
			gomega.Expect(found).To(gomega.BeFalse())
		})

		ginkgo.It("treats a 404 as an outage error, never as not-found", func() {
			status = http.StatusNotFound
			payload = `{"error":"not_found"}`

			_, found, err := source.TaskByID(ctx, "/vaults/private-personal", sweepgate.Task{ID: "missing"})

			gomega.Expect(err).NotTo(gomega.BeNil())
			gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
			gomega.Expect(found).To(gomega.BeFalse())
		})
	})

	ginkgo.Describe("ListTasks", func() {
		ginkgo.It("reads the typed list projection for one vault", func() {
			payload = `{"items":[{"id":"t1","title":"Alpha","path":"25 Tasks/Alpha.md","status":"in_progress","phase":"execution","role":"agent","mode":"headless","flag":true,"flag_set_by":"operator","vault":"private-personal","goals":["[[Goal A]]"],"blocked_by":["[[Blocker A]]"],"claude_session_id":"sid-1","metrics_sessions":["sess-m1"],"defer_date":"2026-12-31T00:00:00Z","declared_wait":"card abcd1234","progress_hash":"abc","met":"1/2","updated_at":"2026-12-18T00:00:00Z"}]}`

			tasks, err := source.ListTasks(ctx, "/vaults/private-personal")

			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(tasks).To(gomega.HaveLen(1))
			task := tasks[0]
			// Every projected field is pinned to the Task field it feeds, so a
			// projection and a mapping that drift apart fail here.
			gomega.Expect(task.ID).To(gomega.Equal("t1"))
			gomega.Expect(task.Name).To(gomega.Equal("Alpha"))
			gomega.Expect(task.Status).To(gomega.Equal("in_progress"))
			gomega.Expect(task.Phase).To(gomega.Equal("execution"))
			gomega.Expect(task.OperatorFlagged).To(gomega.BeTrue())
			gomega.Expect(task.Role).To(gomega.Equal("agent"))
			gomega.Expect(task.Mode).To(gomega.Equal("headless"))
			gomega.Expect(task.Session).To(gomega.Equal("sid-1"))
			gomega.Expect(task.SessionIDs).To(gomega.Equal([]string{"sid-1", "sess-m1"}))
			gomega.Expect(task.Goals).To(gomega.Equal([]string{"Goal A"}))
			gomega.Expect(task.BlockedBy).To(gomega.Equal([]string{"Blocker A"}))
			gomega.Expect(task.DeferDate).To(gomega.Equal("2026-12-31T00:00:00Z"))
			gomega.Expect(task.DeclaredWait).To(gomega.Equal("card abcd1234"))
			gomega.Expect(task.ProgressHash).To(gomega.Equal("abc"))
			gomega.Expect(task.Met).To(gomega.Equal("1/2"))
			gomega.Expect(task.BodyDerived).To(gomega.BeTrue())
			gomega.Expect(task.Mtime).To(gomega.Equal(time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)))
			gomega.Expect(taskListFields).To(gomega.Equal([]string{
				"id", "title", "path", "status", "phase", "flag", "flag_set_by",
				"role", "mode", "claude_session_id", "metrics_sessions", "goals",
				"blocked_by", "defer_date", "declared_wait", "progress_hash", "met",
				"updated_at",
			}))
			gomega.Expect(requests).To(gomega.Equal([]string{
				"/api/v1/tasks?vault=private-personal&fields=" +
					"id,title,path,status,phase,flag,flag_set_by,role,mode," +
					"claude_session_id,metrics_sessions,goals,blocked_by,defer_date," +
					"declared_wait,progress_hash,met,updated_at",
			}))
		})

		ginkgo.It("falls back to the full vault list when an older vault-api refuses a projected field", func() {
			var seen []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen = append(seen, r.URL.Path+"?"+r.URL.RawQuery)
				if strings.Contains(r.URL.RawQuery, "fields=") {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":"unknown_field","field":"declared_wait"}`))
					return
				}
				_, _ = w.Write([]byte(`{"items":[{"id":"t1","title":"Alpha","path":"25 Tasks/Alpha.md","status":"in_progress","claude_session_id":"sid-1"}]}`))
			}))
			defer srv.Close()
			legacy := &VaultAPITaskSource{
				Client: HTTPVaultAPIClient{BaseURL: srv.URL + "/api/v1"},
			}

			tasks, err := legacy.ListTasks(ctx, "/vaults/private-personal")

			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(tasks).To(gomega.HaveLen(1))
			gomega.Expect(tasks[0].Name).To(gomega.Equal("Alpha"))
			gomega.Expect(tasks[0].Session).To(gomega.Equal("sid-1"))
			gomega.Expect(seen).To(gomega.HaveLen(2))
			gomega.Expect(seen[1]).To(gomega.Equal("/api/v1/tasks?vault=private-personal"))
		})

		ginkgo.It("answers an empty list for a registered vault with no rows", func() {
			payload = `{"items":[]}`

			tasks, err := source.ListTasks(ctx, "/vaults/private-personal")

			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(tasks).To(gomega.BeEmpty())
		})

		ginkgo.It("reads a row whose fields are absent as zero values", func() {
			payload = `{"items":[{"id":"t1","title":"Alpha"}]}`

			tasks, err := source.ListTasks(ctx, "/vaults/private-personal")

			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(tasks).To(gomega.HaveLen(1))
			gomega.Expect(tasks[0].Name).To(gomega.Equal("Alpha"))
			gomega.Expect(tasks[0].Status).To(gomega.BeEmpty())
			gomega.Expect(tasks[0].Phase).To(gomega.BeEmpty())
			gomega.Expect(tasks[0].Role).To(gomega.BeEmpty())
			gomega.Expect(tasks[0].Session).To(gomega.BeEmpty())
			gomega.Expect(tasks[0].Goals).To(gomega.BeEmpty())
			gomega.Expect(tasks[0].BlockedBy).To(gomega.BeEmpty())
			gomega.Expect(tasks[0].DeferDate).To(gomega.BeEmpty())
			gomega.Expect(tasks[0].DeclaredWait).To(gomega.BeEmpty())
			gomega.Expect(tasks[0].ProgressHash).To(gomega.BeEmpty())
			gomega.Expect(tasks[0].Met).To(gomega.BeEmpty())
			gomega.Expect(tasks[0].OperatorFlagged).To(gomega.BeFalse())
			gomega.Expect(tasks[0].BodyDerived).To(gomega.BeFalse())
		})

		ginkgo.It("reports an outage as an error, never as no rows", func() {
			status = http.StatusInternalServerError
			payload = `{"error":"boom"}`

			tasks, err := source.ListTasks(ctx, "/vaults/private-personal")

			gomega.Expect(err).NotTo(gomega.BeNil())
			gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
			gomega.Expect(tasks).To(gomega.BeNil())
		})
	})
})
