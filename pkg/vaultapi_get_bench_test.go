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
// plus the row decode, which is what `get` is.
//
// The payload is the shape the live index serves — measured 2026-12-11, one
// vault's task list was 15 354 items / 10.5 MB. It exists so the `io.ReadAll`
// removal has a before/after number rather than an argument: the same body is
// buffered once by the streaming decoder instead of twice.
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
	sb.WriteString(`]}`)
	return []byte(sb.String())
}
