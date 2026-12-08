// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These tests assert the Go port against fixtures CAPTURED FROM THE PYTHON at the
// revision named in testdata/fleet-sweep/README.md. They are never regenerated from
// the Go's own output, which would make the comparison self-referential.

type sweepBucketsFixture struct {
	ResolveBaseURL []struct {
		In      *string `json:"in"`
		Origin  *string `json:"origin"`
		Problem *string `json:"problem"`
	} `json:"resolve_base_url"`
	RefuseUnsafeSubject []struct {
		In      string  `json:"in"`
		Problem *string `json:"problem"`
	} `json:"refuse_unsafe_subject"`
	CountBuckets []struct {
		In     []map[string]string `json:"in"`
		Counts map[string]int      `json:"counts"`
		Line   string              `json:"line"`
	} `json:"count_buckets"`
}

func loadSweepBucketsFixture(t *testing.T) sweepBucketsFixture {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "testdata", "fleet-sweep", "sweep_buckets.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fixture sweepBucketsFixture
	if err := json.Unmarshal(body, &fixture); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	return fixture
}

func TestSweepBucketsResolveBaseURL(t *testing.T) {
	// The environment value is an ARGUMENT, never a lookup: an empty one here is what
	// the flag wiring passes when `$SUPERVISOR_WRAPPER_URL` is unset.
	for _, row := range loadSweepBucketsFixture(t).ResolveBaseURL {
		input := ""
		if row.In != nil {
			input = *row.In
		}
		wantOrigin := ""
		if row.Origin != nil {
			wantOrigin = *row.Origin
		}
		wantProblem := ""
		if row.Problem != nil {
			wantProblem = *row.Problem
		}
		origin, problem := SweepBucketsResolveBaseURL(input, "")
		if origin != wantOrigin {
			t.Errorf("resolve(%q) origin = %q, want %q", input, origin, wantOrigin)
		}
		if problem != wantProblem {
			t.Errorf("resolve(%q) problem = %q, want %q", input, problem, wantProblem)
		}
	}
}

func TestSweepBucketsResolveBaseURLFallsThroughToTheEnvironmentValue(t *testing.T) {
	origin, problem := SweepBucketsResolveBaseURL("", "http://127.0.0.1:18091")
	if problem != "" || origin != "http://127.0.0.1:18091" {
		t.Fatalf("origin = %q, problem = %q", origin, problem)
	}
}

func TestSweepBucketsRefuseUnsafeSubject(t *testing.T) {
	for _, row := range loadSweepBucketsFixture(t).RefuseUnsafeSubject {
		want := ""
		if row.Problem != nil {
			want = *row.Problem
		}
		if got := SweepBucketsRefuseUnsafeSubject(row.In); got != want {
			t.Errorf("refuse(%q) = %q, want %q", row.In, got, want)
		}
	}
}

func TestSweepBucketsCount(t *testing.T) {
	for _, row := range loadSweepBucketsFixture(t).CountBuckets {
		rows := make([]SweepBucketRow, 0, len(row.In))
		for _, entry := range row.In {
			rows = append(rows, SweepBucketRow{
				Name:   entry["name"],
				Bucket: entry["bucket"],
			})
		}
		counts := SweepBucketsCount(rows)
		got := make(map[string]int, len(counts))
		for _, count := range counts {
			got[count.Bucket] = count.Count
		}
		if len(got) != len(row.Counts) {
			t.Errorf("count(%v) = %v, want %v", row.In, got, row.Counts)
			continue
		}
		for bucket, want := range row.Counts {
			if got[bucket] != want {
				t.Errorf("count(%v)[%q] = %d, want %d", row.In, bucket, got[bucket], want)
			}
		}
		if line := SweepBucketsRenderPagesLine(counts); line != row.Line {
			t.Errorf("line(%v) = %q, want %q", row.In, line, row.Line)
		}
	}
}

func TestSweepBucketsFetchRowsRejectsANullBody(t *testing.T) {
	// A `null` body must be refused, never read as an empty bucket set. Go's
	// Unmarshal into a slice accepts `null` and yields a nil slice, so decoding
	// straight into a slice would make this a silent empty success.
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write([]byte(`null`))
	}))
	defer server.Close()

	_, reason := SweepBucketsFetchRows(t.Context(), SweepBucketsDefaultClient(), server.URL, "Deploy")
	if reason != "body is not a row list" {
		t.Fatalf("reason = %q, want %q", reason, "body is not a row list")
	}
}

func TestSweepBucketsFetchRowsRejectsARowWithoutABucket(t *testing.T) {
	// Not a fixture row: this pins the refusal message a caller renders, which the
	// fixture set does not reach because it exercises the pure counters only.
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`[{"name":"x","bucket":""}]`))
	}))
	defer server.Close()

	_, reason := SweepBucketsFetchRows(t.Context(), SweepBucketsDefaultClient(), server.URL, "Deploy")
	if reason != "row without a bucket: x" {
		t.Fatalf("reason = %q, want %q", reason, "row without a bucket: x")
	}
}

func TestSweepBucketsRefusesARedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.Redirect(writer, request, "/elsewhere", http.StatusFound)
	}))
	defer server.Close()

	_, reason := SweepBucketsFetchRows(t.Context(), SweepBucketsDefaultClient(), server.URL, "Deploy")
	// The point is that the 3xx was NOT followed: it surfaces as an HTTP error with the
	// redirect's own body, exactly as urllib's HTTPError did. The body text is the Go
	// test server's HTML, so only the prefix is asserted.
	if !strings.HasPrefix(reason, "HTTP 302: ") {
		t.Fatalf("reason = %q, want an HTTP 302 refusal", reason)
	}
}
