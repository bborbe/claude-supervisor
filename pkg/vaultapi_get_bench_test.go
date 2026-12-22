// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// BenchmarkListAllDecode measures one whole-vault list read: the transport read
// plus the row decode, which is what fetchListRows is.
//
// The payload is the shape the live index serves — measured 2026-12-11, one
// vault's task list was 15 354 items / 10.5 MB — including the trailing `total`
// the decode sizes its row slice from. It exists so the decode changes have a
// before/after number rather than an argument.
func BenchmarkListAllDecode(b *testing.B) {
	body := vaultListFixture(15000)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	defer server.Close()

	client := HTTPVaultAPIClient{BaseURL: server.URL + "/api/v1"}
	ctx := context.Background()

	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rows, err := client.ListAll(ctx, "task")
		if err != nil {
			b.Fatal(err)
		}
		if len(rows) != 15000 {
			b.Fatalf("expected 15000 rows, got %d", len(rows))
		}
	}
}

// vaultListFixture renders `n` rows of the list projection.
func vaultListFixture(n int) []byte {
	var sb strings.Builder
	sb.WriteString(`{"items":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		fmt.Fprintf(&sb,
			`{"id":"id-%d","title":"Task %d","vault":"private-personal","path":"25 Tasks/Task %d.md",`+
				`"status":"in_progress","phase":"execution","flag":true,"running":false,`+
				`"claude_session_id":"session-%d","defer_date":"2026-12-20",`+
				`"flag_set_by":"operator","assignee":"bborbe","role":"agent",`+
				`"mode":"headless","priority":1,"goals":["Goal"],"blocked_by":[]}`,
			i, i, i, i)
	}
	fmt.Fprintf(&sb, `],"total":%d}`, n)
	return []byte(sb.String())
}

// BenchmarkListVaultProjectedDecode measures the vault-scoped list the spawn
// path reads: the full row list against the field projection taskRowByTitle
// asks for. Measured 2026-12-14 on the live index: the private-personal task
// list is 15 989 rows, 15.04 MB full and 3.28 MB projected to the six lookup
// fields.
func BenchmarkListVaultProjectedDecode(b *testing.B) {
	const rows = 16000
	full := vaultLiveTaskListFixture(rows)
	projected := vaultProjectedTaskListFixture(rows)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("fields") != "" {
			_, _ = w.Write(projected)
			return
		}
		_, _ = w.Write(full)
	}))
	defer server.Close()

	client := HTTPVaultAPIClient{BaseURL: server.URL + "/api/v1"}
	ctx := context.Background()

	b.Run("full", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			list, err := client.ListVault(ctx, "task", "private-personal")
			if err != nil {
				b.Fatal(err)
			}
			if len(list) != rows {
				b.Fatalf("expected %d rows, got %d", rows, len(list))
			}
		}
	})
	b.Run("projected", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			list, err := client.ListVaultFields(ctx, "task", "private-personal", taskRowLookupFields)
			if err != nil {
				b.Fatal(err)
			}
			if len(list) != rows {
				b.Fatalf("expected %d rows, got %d", rows, len(list))
			}
		}
	})
}

// vaultLiveTaskListFixture renders `n` task rows in the shape the live index
// serves (measured 2026-12-14: 15 989 private-personal rows, 15.04 MB).
func vaultLiveTaskListFixture(n int) []byte {
	var sb strings.Builder
	sb.WriteString(`{"items":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		fmt.Fprintf(&sb,
			`{"id":"fe79e8f3-%04d","title":"A Closer Naming an Unanswerable Gate Freezes a Headless Worker With No Exit %d",`+
				`"path":"25 Tasks/A Closer Naming an Unanswerable Gate Freezes a Headless Worker With No Exit %d.md",`+
				`"status":"completed","phase":"done","task_type":"","stage":"","assignee":"bborbe",`+
				`"goals":["[[No Session Sits Idle Unnoticed and a Lapsed Manager Is Detected]]"],`+
				`"cluster":null,"flag":false,"running":false,"vault":"private-personal",`+
				`"updated_at":"2026-12-14T16:48:01.540973553Z","completed_date":"2026-11-06T02:15:42.640356+01:00",`+
				`"blocked_by":[],"priority":3,"due_date":null,"planned_date":null,`+
				`"claude_session_id":"be26bd09-8487-403a-9de4-02947fa3f8e2",`+
				`"jira":null,"mode":"headless","role":"agent","stopped":false,"flag_set_by":"",`+
				`"open_questions":[],"metrics_sessions":["be26bd09-8487-403a-9de4-02947fa3f8e2",`+
				`"c1d3a4e5-1111-4222-8333-944455556666"],"progress_hash":"5cb44052b622a1bf","met":"14/14",`+
				`"target_vault":"","created_by":"","recurring":"","launcher":"","defer_date":""}`,
			i, i, i)
	}
	sb.WriteString(`]}`)
	return []byte(sb.String())
}

// vaultProjectedTaskListFixture renders `n` rows of the task lookup projection —
// the six fields taskRowByTitle requests.
func vaultProjectedTaskListFixture(n int) []byte {
	var sb strings.Builder
	sb.WriteString(`{"items":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		fmt.Fprintf(&sb,
			`{"id":"fe79e8f3-%04d","title":"A Closer Naming an Unanswerable Gate Freezes a Headless Worker With No Exit %d",`+
				`"status":"completed","vault":"private-personal",`+
				`"claude_session_id":"be26bd09-8487-403a-9de4-02947fa3f8e2","launcher":""}`,
			i, i)
	}
	sb.WriteString(`]}`)
	return []byte(sb.String())
}
