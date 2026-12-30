// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOperatorCardCheckerTrustsOnlyOperatorEvidence(t *testing.T) {
	ctx := context.Background()
	row := OpenRow{Kind: OpenKindTopic, Vault: "private-personal", Name: "Development Pipeline Throughput"}

	cases := []struct {
		name string
		body string
		want bool
	}{
		{
			name: "board answer with exact subject",
			body: `{"payload":"open this row?","context":"","answered_at":"2026-12-30T09:00:00Z",` +
				`"answered_by":"attention-board","answer":{"kind":"option","value":"yes","answerer":"operator"},` +
				`"answered_client":{"remote_addr":"127.0.0.1:51848","automation":false},` +
				`"subject":{"kind":"topic","vault":"private-personal","name":"Development Pipeline Throughput"}}`,
			want: true,
		},
		{
			name: "operator arm with obsidian link",
			body: `{"payload":"pick","context":"Task: [Development Pipeline Throughput](obsidian://open?vault=private-personal&file=23%20Topics%2FDevelopment%20Pipeline%20Throughput)",` +
				`"answered_at":"2026-12-30T09:00:00Z","answered_by":"operator","answer":{"kind":"option","value":"yes"},` +
				`"answered_client":{"remote_addr":"127.0.0.1:51848","automation":false}}`,
			want: true,
		},
		{
			name: "manager answerer is never operator consent",
			body: `{"payload":"pick","context":"[[Development Pipeline Throughput]]","answered_at":"2026-12-30T09:00:00Z",` +
				`"answered_by":"operator","answer":{"kind":"option","value":"yes","answerer":"manager"},` +
				`"answered_client":{"remote_addr":"127.0.0.1:51848","automation":false}}`,
			want: false,
		},
		{
			name: "declared non-operator arm",
			body: `{"payload":"pick","context":"[[Development Pipeline Throughput]]","answered_at":"2026-12-30T09:00:00Z",` +
				`"answered_by":"gate-answerer","answer":{"kind":"option","value":"yes"},` +
				`"answered_client":{"remote_addr":"127.0.0.1:51848","automation":false}}`,
			want: false,
		},
		{
			name: "automation client is not the operator",
			body: `{"payload":"pick","context":"[[Development Pipeline Throughput]]","answered_at":"2026-12-30T09:00:00Z",` +
				`"answered_by":"operator","answer":{"kind":"option","value":"yes"},` +
				`"answered_client":{"remote_addr":"127.0.0.1:51848","automation":true}}`,
			want: false,
		},
		{
			name: "non-loopback client is not the operator board",
			body: `{"payload":"pick","context":"[[Development Pipeline Throughput]]","answered_at":"2026-12-30T09:00:00Z",` +
				`"answered_by":"operator","answer":{"kind":"option","value":"yes"},` +
				`"answered_client":{"remote_addr":"10.0.0.5:51848","automation":false}}`,
			want: false,
		},
		{
			name: "missing answered_client fails closed",
			body: `{"payload":"pick","context":"[[Development Pipeline Throughput]]","answered_at":"2026-12-30T09:00:00Z",` +
				`"answered_by":"operator","answer":{"kind":"option","value":"yes"}}`,
			want: false,
		},
		{
			name: "subject names a different row",
			body: `{"payload":"pick","context":"","answered_at":"2026-12-30T09:00:00Z","answered_by":"operator",` +
				`"answer":{"kind":"option","value":"yes"},"answered_client":{"remote_addr":"127.0.0.1:1","automation":false},` +
				`"subject":{"kind":"topic","vault":"private-personal","name":"Development Pipeline Throughput Planning"}}`,
			want: false,
		},
		{
			name: "substring of a longer row name is not a match",
			body: `{"payload":"pick","context":"Development Pipeline Throughput Planning","answered_at":"2026-12-30T09:00:00Z",` +
				`"answered_by":"operator","answer":{"kind":"option","value":"yes"},` +
				`"answered_client":{"remote_addr":"127.0.0.1:1","automation":false}}`,
			want: false,
		},
		{
			name: "unanswered card",
			body: `{"payload":"pick","context":"[[Development Pipeline Throughput]]","answered_by":"operator"}`,
			want: false,
		},
		{
			name: "declined answer",
			body: `{"payload":"pick","context":"[[Development Pipeline Throughput]]","answered_at":"2026-12-30T09:00:00Z",` +
				`"answered_by":"operator","answer":{"kind":"option","value":"decline"},` +
				`"answered_client":{"remote_addr":"127.0.0.1:1","automation":false}}`,
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			checker := NewHTTPOperatorCardChecker(server.URL, nil)
			got, err := checker.OperatorAnsweredForRow(ctx, "0123456789abcdef0123456789abcdef", row)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCallerRoleReaderReadsLedgerRole(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/1.0/session-ledger/sid-human":
			_, _ = w.Write([]byte(`{"session_id":"sid-human","role":"human"}`))
		case "/api/1.0/session-ledger/sid-missing":
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer server.Close()
	reader := NewHTTPCallerRoleReader(server.URL, nil)

	role, err := reader.Role(ctx, "sid-human")
	if err != nil || role != "human" {
		t.Fatalf("human: got role=%q err=%v", role, err)
	}
	role, err = reader.Role(ctx, "sid-missing")
	if err != nil || role != "" {
		t.Fatalf("missing: got role=%q err=%v", role, err)
	}
	if _, err := reader.Role(ctx, "sid-error"); err == nil {
		t.Fatalf("error: want error on non-200")
	}
}
