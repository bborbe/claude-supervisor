// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedblockers_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/flaggedblockers"
)

// TestIndexReadsApprovalFromTypedListRowNotDisk asserts the approval record
// comes from the list row the client served: a disk page that disagrees is
// ignored, and the record endpoint is never fetched.
func TestIndexReadsApprovalFromTypedListRowNotDisk(t *testing.T) {
	// The disk page carries an approval; the client's row says none. The client's
	// answer must win because flaggedblockers reads only the vault-api rows.
	vault := t.TempDir()
	dir := filepath.Join(vault, "25 Tasks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	diskPage := "---\nstatus: in_progress\nphase: todo\napproved_at: 2026-01-01\n---\n"
	if err := os.WriteFile(filepath.Join(dir, "Some Task.md"), []byte(diskPage), 0o644); err != nil {
		t.Fatal(err)
	}

	var requests []string
	index := flaggedblockers.NewIndex(func(rawURL string) (any, error) {
		requests = append(requests, rawURL)
		if strings.Contains(rawURL, "/api/v1/tasks?status=") {
			return map[string]any{"items": []any{
				map[string]any{
					"id": "t1", "title": "Some Task", "vault": "v",
					"status": "in_progress", "phase": "todo",
				},
				map[string]any{
					"id": "t2", "title": "Approved Task", "vault": "v",
					"status": "in_progress", "phase": "todo", "approved_at": "2026-02-02",
				},
			}}, nil
		}
		return map[string]any{"items": []any{}}, nil
	}, "http://vault-api")
	if index.Err() != nil {
		t.Fatalf("index err = %v", index.Err())
	}

	unapproved := index.Get("v", "Some Task")
	if unapproved == nil {
		t.Fatal("Some Task row missing")
	}
	if action, _ := flaggedblockers.ActionFor(unapproved, "", nil, nil, time.Now()); action != "approve" {
		t.Fatalf("client row without approval must read unapproved, got %q", action)
	}
	approved := index.Get("v", "Approved Task")
	if approved == nil {
		t.Fatal("Approved Task row missing")
	}
	if action, why := flaggedblockers.ActionFor(approved, "", nil, nil, time.Now()); action != "check" || !strings.Contains(why, "approval") {
		t.Fatalf("client row with approved_at must read approved-todo, got %q (%s)", action, why)
	}
	for _, r := range requests {
		if strings.Contains(r, "/api/v1/tasks/") && !strings.Contains(r, "/api/v1/tasks?") {
			t.Fatalf("record endpoint must not be fetched, saw %s", r)
		}
	}
}

// TestIndexReportsOutage asserts a vault-api failure is surfaced, never read as
// an empty page set.
func TestIndexReportsOutage(t *testing.T) {
	index := flaggedblockers.NewIndex(func(string) (any, error) {
		return nil, errors.New("vault-api unavailable")
	}, "http://vault-api")
	if index.Err() == nil {
		t.Fatal("an outage must set Index.Err()")
	}
	if page := index.Get("v", "Some Task"); page != nil {
		t.Fatalf("an outage must not fabricate a page, got %v", page)
	}
}
