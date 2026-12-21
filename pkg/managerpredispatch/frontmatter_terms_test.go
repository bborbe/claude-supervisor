// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the license file.

package managerpredispatch

import (
	"bytes"
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

// regexScalar is the regex fmScalar used before the direct scan: the parity
// oracle for the scan's edge cases.
func regexScalar(fm, key string) string {
	re := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:\s*(.*)$`)
	match := re.FindStringSubmatch(fm)
	if match == nil {
		return ""
	}
	return strings.TrimSpace(match[1])
}

func TestFmScalarMatchesTheRegexOnEdgeCases(t *testing.T) {
	fms := []string{
		"",
		"status: in_progress\nphase: execution",
		"status:\n  next-line-value\nphase: x",
		" status: leading-space-is-not-a-key",
		"status:   padded value   \n",
		"claude_session_id: \"quoted-id\"\n",
		"created_date: 2026-12-21T10:00:00Z",
		"status: first\nstatus: second",
		"key: value\r\nstatus: crlf\r\n",
		"status:\n\n\n   \n  after-blank-lines",
		"status:",
		"a: b\nstatus: after-another-key",
		"status: value-with: colon",
		"xstatus: not-the-key\nstatus: real",
	}
	keys := []string{"status", "claude_session_id", "created_date", "phase", "missing"}
	for _, fm := range fms {
		for _, key := range keys {
			if got, want := fmScalar(fm, key), regexScalar(fm, key); got != want {
				t.Errorf("fmScalar(%q, %q) = %q, want %q", fm, key, got, want)
			}
		}
	}
}

func TestFrontmatterTermsAnswersIDsAndScalars(t *testing.T) {
	fms := []string{
		"status: in_progress\nclaude_session_id: primary\ncreated_date: 2026-12-01\n" +
			"metrics_sessions:\n    - session_id: second\n",
		"status: completed",
	}
	response := handleAPIRequest(context.Background(), apiRequest{
		Op:  "frontmatter_terms",
		Fms: fms,
	})
	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"items":[{"ids":["primary","second"],"status":"in_progress",` +
		`"claude_session_id":"primary","created_date":"2026-12-01"},` +
		`{"ids":[],"status":"completed","claude_session_id":"","created_date":""}]}`
	if string(encoded) != want {
		t.Fatalf("frontmatter_terms = %s, want %s", encoded, want)
	}
}

func TestRunAPIAcceptsAFrontmatterTermsBatch(t *testing.T) {
	request, err := json.Marshal(map[string]any{
		"op":  "frontmatter_terms",
		"fms": []string{"status: next\nclaude_session_id: sid-1\n", "status: done"},
	})
	if err != nil {
		t.Fatal(err)
	}
	stdin := bytes.NewBufferString(string(request) + "\n")
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	code := Run(context.Background(), []string{"--api"}, stdin, stdout, stderr)
	if code != 0 {
		t.Fatalf("Run exit = %d, stderr = %s", code, stderr.String())
	}
	var response struct {
		Items []frontmatterTermsItem `json:"items"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &response); err != nil {
		t.Fatalf("response %q: %v", stdout.String(), err)
	}
	if len(response.Items) != 2 {
		t.Fatalf("items = %d, want 2", len(response.Items))
	}
	if strings.Join(response.Items[0].IDs, ",") != "sid-1" ||
		response.Items[0].Status != "next" || response.Items[0].Session != "sid-1" {
		t.Fatalf("item 0 = %+v", response.Items[0])
	}
	if response.Items[1].Status != "done" || len(response.Items[1].IDs) != 0 {
		t.Fatalf("item 1 = %+v", response.Items[1])
	}
}
