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
	"testing"

	"github.com/bborbe/claude-supervisor/pkg"
)

// serveDecisionVaultAPI answers the vault-api reads the adapter makes: the vault
// list, the projected task list, one task record, one decision record and a 404
// for every other decision name.
func serveDecisionVaultAPI(t *testing.T, root string, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/api/v1/vaults":
		_, _ = w.Write([]byte(`{"items":[` +
			`{"name":"vaultA","path":"` + root + `/vaultA"},` +
			`{"name":"vaultB","path":"` + root + `/vaultB"},` +
			`{"name":"outside","path":"/elsewhere/outside"}]}`))
	case r.URL.Path == "/api/v1/tasks":
		if !strings.Contains(r.URL.RawQuery, "fields=") {
			t.Errorf("task list asked without a projection: %s", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"items":[` +
			`{"id":"task-1","title":"Task One","path":"25 Tasks/Task One.md","vault":"vaultA",` +
			`"status":"in_progress","claude_session_id":"sess-1","task_identifier":"1111",` +
			`"required_decision":"TDR Foo","wide_reach_decision":"pending"},` +
			`{"id":"task-2","title":"Task Two","path":"25 Tasks/Task Two.md","vault":"vaultB"},` +
			`{"id":"task-3","title":"Task Three","path":"25 Tasks/Task Three.md","vault":"outside"}]}`))
	case r.URL.Path == "/api/v1/tasks/task-1":
		_, _ = w.Write([]byte(`{"frontmatter":{},"body":"\nthe task body\n"}`))
	case r.URL.Path == "/api/v1/decisions/TDR Foo":
		_, _ = w.Write([]byte(`{"name":"TDR Foo","related_task":"1111",` +
			`"acked_revision":"abc123","body":"\nthe decision text\n"}`))
	case strings.HasPrefix(r.URL.Path, "/api/v1/decisions/"):
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"not_found"}`))
	default:
		t.Errorf("unexpected request %s", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

// TestDecisionVaultClientReadsThroughVaultAPI drives the adapter against a fake
// vault-api: rows come from the task list scoped to the vaults under the root,
// the task body from the typed record endpoint, and each decision record from
// the decisions route — a record the route answers 404 for is skipped.
func TestDecisionVaultClientReadsThroughVaultAPI(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"vaultA/40 Decisions", "vaultB/40 Decisions"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o750); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
	}
	for _, name := range []string{"vaultA/40 Decisions/TDR Foo.md", "vaultB/40 Decisions/TDR Gone.md"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("---\n---\n"), 0o600); err != nil {
			t.Fatalf("write record: %v", err)
		}
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveDecisionVaultAPI(t, root, w, r)
	}))
	defer server.Close()

	client := &decisionVaultClient{client: pkg.VaultAPIClientFromEnv(server.URL + "/api/v1")}
	ctx := context.Background()

	rows, err := client.TaskRows(ctx, root)
	if err != nil {
		t.Fatalf("TaskRows: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("TaskRows returned %d rows, want the 2 rows under the root: %+v", len(rows), rows)
	}
	if rows[0].ID != "task-1" || rows[0].TaskIdentifier != "1111" ||
		rows[0].RequiredDecision != "TDR Foo" || rows[0].WideReachDecision != "pending" ||
		rows[0].SessionID != "sess-1" || rows[0].Status != "in_progress" ||
		rows[0].Path != "25 Tasks/Task One.md" || rows[0].Vault != "vaultA" ||
		rows[0].Title != "Task One" {
		t.Fatalf("TaskRows mapped the row wrong: %+v", rows[0])
	}

	body, err := client.TaskBody(ctx, "task-1")
	if err != nil {
		t.Fatalf("TaskBody: %v", err)
	}
	if body != "\nthe task body\n" {
		t.Fatalf("TaskBody = %q", body)
	}

	decisions, err := client.Decisions(ctx, root)
	if err != nil {
		t.Fatalf("Decisions: %v", err)
	}
	if len(decisions) != 1 {
		t.Fatalf("Decisions returned %d records, want 1 (the 404 record skipped): %+v",
			len(decisions), decisions)
	}
	if decisions[0].Name != "TDR Foo" || decisions[0].RelatedTask != "1111" ||
		decisions[0].AckedRevision != "abc123" || decisions[0].Body != "\nthe decision text\n" {
		t.Fatalf("Decisions mapped the record wrong: %+v", decisions[0])
	}
}

// TestDecisionVaultClientTaskRowsFailClosed asserts an unreachable vault-api is
// an error, never an empty row set — an empty set would resolve every task to
// `unresolvable` (refuse) instead of reporting the outage, and the caller must
// be able to tell the two apart.
func TestDecisionVaultClientTaskRowsFailClosed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"status":"starting"}`))
	}))
	defer server.Close()

	client := &decisionVaultClient{client: pkg.VaultAPIClientFromEnv(server.URL + "/api/v1")}
	rows, err := client.TaskRows(context.Background(), t.TempDir())
	if err == nil {
		t.Fatalf("TaskRows returned %d rows and no error on a 503", len(rows))
	}
	if !strings.Contains(err.Error(), "vault-api") {
		t.Fatalf("TaskRows error = %v, want a vault-api error", err)
	}
}

// TestDecisionVaultClientDecisionsListedFromRoot asserts the record names come
// from the `40 Decisions` directories under the root the resolver was given.
func TestDecisionVaultClientDecisionsListedFromRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "vaultA", "40 Decisions"), 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "vaultA", "40 Decisions", "TDR Foo.md"),
		[]byte("---\n---\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "vaultA", "40 Decisions", "notes.txt"),
		[]byte("not a record"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	names, err := decisionRecordNames(context.Background(), root)
	if err != nil {
		t.Fatalf("decisionRecordNames: %v", err)
	}
	body, _ := json.Marshal(names)
	if string(body) != `["TDR Foo"]` {
		t.Fatalf("decisionRecordNames = %s", body)
	}
}
