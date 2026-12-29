// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

var _ = ginkgo.Describe("VaultAPITaskSource task log file", func() {
	const (
		pageBody   = "---\n---\n\n# Progress\n- 2026-12-29 — page entry\n"
		logContent = "---\npage_type: log\n---\n\n- 2026-12-29 — log entry\n"
		itemsBody  = `{"items":[{"id":"t1","title":"Alpha","path":"25 Tasks/Alpha.md","status":"in_progress","phase":"execution","progress_hash":"pagehash","met":"0/1","updated_at":"2026-12-18T00:00:00Z"}]}`
	)

	var (
		ctx    context.Context
		server *httptest.Server
		source *VaultAPITaskSource
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			if strings.Contains(r.URL.Path, "/tasks/") {
				_, _ = w.Write([]byte(`{"frontmatter":{},"body":` + jsonString(pageBody) + `}`))
				return
			}
			_, _ = w.Write([]byte(itemsBody))
		}))
		source = &VaultAPITaskSource{
			Client: HTTPVaultAPIClient{BaseURL: server.URL + "/api/v1"},
		}
	})

	ginkgo.AfterEach(func() { server.Close() })

	writeVault := func(withLog bool) (vault string, logMtime string) {
		vault = ginkgo.GinkgoT().TempDir()
		pagePath := filepath.Join(vault, "25 Tasks", "Alpha.md")
		gomega.Expect(os.MkdirAll(filepath.Dir(pagePath), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(pagePath, []byte(pageBody), 0o600)).To(gomega.Succeed())
		if !withLog {
			return vault, ""
		}
		logPath := filepath.Join(vault, "logs", "tasks", "Alpha Log.md")
		gomega.Expect(os.MkdirAll(filepath.Dir(logPath), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(logPath, []byte(logContent), 0o600)).To(gomega.Succeed())
		info, err := os.Stat(logPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		return vault, info.ModTime().Format("2006-01-02T15:04:05.999999999")
	}

	ginkgo.It("reads the progress hash and change instant from the log file when one exists", func() {
		vault, logMtime := writeVault(true)

		tasks, err := source.ListTasks(ctx, vault)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(tasks).To(gomega.HaveLen(1))
		gomega.Expect(tasks[0].ProgressHash).To(gomega.Equal(sweepgate.LogProgressHash(logContent)))
		gomega.Expect(tasks[0].ProgressHash).NotTo(gomega.Equal("pagehash"))
		gomega.Expect(tasks[0].Mtime.Format("2006-01-02T15:04:05.999999999")).
			To(gomega.Equal(logMtime))
	})

	ginkgo.It("keeps the page's progress hash and mtime when the task has no log file", func() {
		vault, _ := writeVault(false)

		tasks, err := source.ListTasks(ctx, vault)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(tasks).To(gomega.HaveLen(1))
		gomega.Expect(tasks[0].ProgressHash).To(gomega.Equal("pagehash"))
		gomega.Expect(tasks[0].Mtime.Year()).To(gomega.Equal(2026))
		gomega.Expect(int(tasks[0].Mtime.Month())).To(gomega.Equal(12))
	})

	ginkgo.It("TaskByID reads the log file too, for a row the list served no body fields", func() {
		vault, logMtime := writeVault(true)
		shallow := sweepgate.Task{
			ID: "t1", Name: "Alpha", Status: "in_progress", Phase: "execution",
		}

		task, found, err := source.TaskByID(ctx, vault, shallow)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(task.ProgressHash).To(gomega.Equal(sweepgate.LogProgressHash(logContent)))
		gomega.Expect(task.Mtime.Format("2006-01-02T15:04:05.999999999")).
			To(gomega.Equal(logMtime))
	})
})
