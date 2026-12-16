// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/decisionresolve"
)

var _ = ginkgo.Describe("decisionVaultClient", func() {
	var (
		root          string
		server        *httptest.Server
		client        *decisionVaultClient
		askedFields   bool
		askedVaults   []string
		askedRecord   string
		taskVault     string
		decisions503  bool
		taskBody503   bool
		vaults503     bool
		vaultsOutside bool
	)

	// serveDecisionVaultAPI answers the vault-api reads the adapter makes: the
	// vault list, the vault-scoped task list, one task record, one decision record
	// and a 404 for every other decision name. The 503 switches exercise the
	// adapter's fail-closed paths.
	serveDecisionVaultAPI := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/vaults":
			if vaults503 {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"status":"starting"}`))
				return
			}
			if vaultsOutside {
				_, _ = w.Write([]byte(`{"items":[` +
					`{"name":"outside","path":"/elsewhere/outside"}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"items":[` +
				`{"name":"vaultA","path":"` + root + `/vaultA"},` +
				`{"name":"vaultB","path":"` + root + `/vaultB"},` +
				`{"name":"outside","path":"/elsewhere/outside"}]}`))
		case r.URL.Path == "/api/v1/tasks":
			askedFields = strings.Contains(r.URL.RawQuery, "fields=")
			vault := r.URL.Query().Get("vault")
			askedVaults = append(askedVaults, vault)
			switch vault {
			case "vaultA":
				_, _ = w.Write([]byte(`{"items":[` +
					`{"id":"task-1","title":"Task One","path":"25 Tasks/Task One.md","vault":"vaultA",` +
					`"status":"in_progress","claude_session_id":"sess-1","task_identifier":"1111",` +
					`"required_decision":"TDR Foo","wide_reach_decision":"pending"}]}`))
			case "vaultB":
				_, _ = w.Write([]byte(`{"items":[` +
					`{"id":"task-2","title":"Task Two","path":"25 Tasks/Task Two.md","vault":"vaultB"}]}`))
			default:
				_, _ = w.Write([]byte(`{"items":[]}`))
			}
		case r.URL.Path == "/api/v1/tasks/task-1":
			taskVault = r.URL.Query().Get("vault")
			if taskBody503 {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"status":"starting"}`))
				return
			}
			_, _ = w.Write([]byte(`{"frontmatter":{},"body":"\nthe task body\n"}`))
		case r.URL.Path == "/api/v1/decisions/TDR Foo":
			askedRecord = r.URL.Query().Get("vault")
			if decisions503 {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"status":"starting"}`))
				return
			}
			_, _ = w.Write([]byte(`{"name":"TDR Foo","related_task":"1111",` +
				`"acked_revision":"abc123","body":"\nthe decision text\n"}`))
		case strings.HasPrefix(r.URL.Path, "/api/v1/decisions/"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not_found"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}

	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		askedFields = false
		askedVaults = nil
		askedRecord = ""
		taskVault = ""
		decisions503 = false
		taskBody503 = false
		vaults503 = false
		vaultsOutside = false
		for _, dir := range []string{"vaultA/40 Decisions", "vaultB/40 Decisions"} {
			gomega.Expect(os.MkdirAll(filepath.Join(root, dir), 0o750)).To(gomega.Succeed())
		}
		gomega.Expect(os.WriteFile(filepath.Join(root, "vaultA/40 Decisions/TDR Foo.md"),
			[]byte("---\n---\n"), 0o600)).To(gomega.Succeed())
		server = httptest.NewServer(http.HandlerFunc(serveDecisionVaultAPI))
		client = &decisionVaultClient{client: pkg.VaultAPIClientFromEnv(server.URL + "/api/v1")}
	})

	ginkgo.AfterEach(func() {
		server.Close()
	})

	ginkgo.It("reads rows, body and decisions through vault-api", func() {
		ctx := context.Background()
		rows, err := client.TaskRows(ctx, root)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(askedFields).To(gomega.BeTrue(), "task list asked without a projection")
		gomega.Expect(askedVaults).To(gomega.Equal([]string{"vaultA", "vaultB"}),
			"want one vault-scoped read per vault under the root, never the unscoped list")
		gomega.Expect(rows).To(gomega.HaveLen(2), "want the 2 rows under the root")
		gomega.Expect(rows[0]).To(gomega.Equal(decisionVaultClientRow(
			"task-1", "Task One", "25 Tasks/Task One.md", "vaultA", "in_progress", "sess-1",
			"1111", "TDR Foo", "pending")))
		gomega.Expect(rows[1].ID).To(gomega.Equal("task-2"))

		body, err := client.TaskBody(ctx, "task-1", "vaultA")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(body).To(gomega.Equal("\nthe task body\n"))
		gomega.Expect(taskVault).To(gomega.Equal("vaultA"),
			"the task page read must carry the row's vault qualifier")

		decisions, err := client.Decisions(ctx, root)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(decisions).To(gomega.HaveLen(1))
		gomega.Expect(askedRecord).To(gomega.Equal("vaultA"),
			"the decision record read must carry the vault the name came from")
		gomega.Expect(decisions[0].Name).To(gomega.Equal("TDR Foo"))
		gomega.Expect(decisions[0].RelatedTask).To(gomega.Equal("1111"))
		gomega.Expect(decisions[0].AckedRevision).To(gomega.Equal("abc123"))
		gomega.Expect(decisions[0].Body).To(gomega.Equal("\nthe decision text\n"))
	})

	ginkgo.It("fails closed when a discovered decision record answers 404", func() {
		// A record the decisions route cannot serve (it serves only vault-api's
		// primary vault) must be an error, never a silently skipped record: the
		// task whose pending state rests on it would otherwise resolve to none.
		gomega.Expect(os.WriteFile(filepath.Join(root, "vaultB/40 Decisions/TDR Hidden.md"),
			[]byte("---\n---\n"), 0o600)).To(gomega.Succeed())
		decisions, err := client.Decisions(context.Background(), root)
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("TDR Hidden"))
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("vaultB"))
		gomega.Expect(decisions).To(gomega.BeEmpty())
	})

	ginkgo.It("fails closed when the task list is unavailable", func() {
		server.Close()
		rows, err := client.TaskRows(context.Background(), root)
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(rows).To(gomega.BeEmpty())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("vault-api"))
	})

	ginkgo.It("fails closed when the vault list is unavailable", func() {
		vaults503 = true
		rows, err := client.TaskRows(context.Background(), root)
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(rows).To(gomega.BeEmpty())
	})

	ginkgo.It("fails closed when no configured vault lies under the root", func() {
		vaultsOutside = true
		rows, err := client.TaskRows(context.Background(), root)
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("incomplete scan"))
		gomega.Expect(rows).To(gomega.BeEmpty())
	})

	ginkgo.It("fails closed when the task record is unavailable", func() {
		taskBody503 = true
		body, err := client.TaskBody(context.Background(), "task-1", "vaultA")
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(body).To(gomega.BeEmpty())
	})

	ginkgo.It("fails closed when a decision record is unavailable", func() {
		decisions503 = true
		decisions, err := client.Decisions(context.Background(), root)
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(decisions).To(gomega.BeEmpty())
	})

	ginkgo.It("lists the record names from a vault's 40 Decisions directory", func() {
		gomega.Expect(os.WriteFile(filepath.Join(root, "vaultA/40 Decisions/notes.txt"),
			[]byte("not a record"), 0o600)).To(gomega.Succeed())
		names, err := decisionRecordNames(context.Background(), filepath.Join(root, "vaultA"))
		gomega.Expect(err).To(gomega.BeNil())
		body, err := json.Marshal(names)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(string(body)).To(gomega.Equal(`["TDR Foo"]`))
	})

	ginkgo.It("errors on an unreadable 40 Decisions directory rather than dropping its records", func() {
		if os.Geteuid() == 0 {
			ginkgo.Skip("root ignores directory permissions")
		}
		dir := filepath.Join(root, "vaultA/40 Decisions")
		gomega.Expect(os.Chmod(dir, 0o000)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() { _ = os.Chmod(dir, 0o750) })

		names, err := decisionRecordNames(context.Background(), filepath.Join(root, "vaultA"))
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(names).To(gomega.BeEmpty())
	})

	ginkgo.It("errors on an unreadable vault directory rather than treating it as absent", func() {
		if os.Geteuid() == 0 {
			ginkgo.Skip("root ignores directory permissions")
		}
		dir := filepath.Join(root, "vaultA")
		gomega.Expect(os.Chmod(dir, 0o000)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() { _ = os.Chmod(dir, 0o750) })

		names, err := decisionRecordNames(context.Background(), dir)
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(names).To(gomega.BeEmpty())
	})

	ginkgo.It("ignores a regular file under the root instead of failing every resolve", func() {
		gomega.Expect(os.WriteFile(filepath.Join(root, "README.md"),
			[]byte("a note, not a vault"), 0o600)).To(gomega.Succeed())
		decisions, err := client.Decisions(context.Background(), root)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(decisions).To(gomega.HaveLen(1))
	})

	ginkgo.It("builds the client from VAULT_API_URL, falling back to the default", func() {
		ginkgo.GinkgoT().Setenv("VAULT_API_URL", " http://example.invalid/api/v1 ")
		gomega.Expect(newDecisionVaultClient().client.BaseURL).
			To(gomega.Equal("http://example.invalid/api/v1"))

		ginkgo.GinkgoT().Setenv("VAULT_API_URL", "")
		gomega.Expect(newDecisionVaultClient().client.BaseURL).
			To(gomega.Equal(pkg.DefaultVaultAPIURL))
	})
})

// decisionVaultClientRow is the TaskRow the fake vault-api's task-1 row maps to.
func decisionVaultClientRow(
	id, title, path, vault, status, sessionID, taskIdentifier, required, wideReach string,
) decisionresolve.TaskRow {
	return decisionresolve.TaskRow{
		ID: id, Title: title, Path: path, Vault: vault, Status: status,
		SessionID: sessionID, TaskIdentifier: taskIdentifier,
		RequiredDecision: required, WideReachDecision: wideReach,
	}
}
