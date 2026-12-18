// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerquiet

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// stubSubjectSource is a SubjectSource that answers with one fixed document.
type stubSubjectSource struct {
	doc   sweepgate.PageDocument
	found bool
	err   error
}

func (s stubSubjectSource) ListSubjects(
	context.Context, string, string,
) ([]string, error) {
	return nil, s.err
}

func (s stubSubjectSource) Page(
	context.Context, string, string,
) (sweepgate.PageDocument, bool, error) {
	return s.doc, s.found, s.err
}

func exemptionTracked() []sweepgate.Task {
	return []sweepgate.Task{{Goals: []string{"Goal A"}}}
}

func TestResolveExemptionReadsTypedFieldAndClientWinsOverDisk(t *testing.T) {
	// The disk page says the subject is exempt; the client's typed answer says it
	// is not. The client's answer must win — the reader never opens the page file.
	vault := t.TempDir()
	dir := filepath.Join(vault, "24 Goals")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	page := "---\nstatus: in_progress\nquiet_check_exempt: disk-reason\n---\n"
	if err := os.WriteFile(filepath.Join(dir, "Goal A.md"), []byte(page), 0o644); err != nil {
		t.Fatal(err)
	}

	got := ResolveExemption(
		context.Background(),
		stubSubjectSource{doc: sweepgate.PageDocument{QuietCheckExempt: "client-reason"}, found: true},
		vault,
		[]string{"Goal A"},
		exemptionTracked(),
	)
	if got.Reason != "client-reason" {
		t.Fatalf("Reason = %q, want client-reason", got.Reason)
	}
	if len(got.Pages) != 1 || got.Pages[0] != "Goal A" {
		t.Fatalf("Pages = %v, want [Goal A]", got.Pages)
	}

	none := ResolveExemption(
		context.Background(),
		stubSubjectSource{doc: sweepgate.PageDocument{}, found: true},
		vault,
		[]string{"Goal A"},
		exemptionTracked(),
	)
	if none.Reason != "" || len(none.Pages) != 0 {
		t.Fatalf("empty typed field must not exempt, got %+v", none)
	}
}

func TestResolveExemptionFailsClosedOnVaultAPIOutage(t *testing.T) {
	got := ResolveExemption(
		context.Background(),
		stubSubjectSource{err: pkg.ErrVaultAPIUnavailable},
		"/vaults/private-personal",
		[]string{"Goal A"},
		exemptionTracked(),
	)
	if got.Reason != "" || len(got.Pages) != 0 {
		t.Fatalf("an outage must not exempt (the subject stays armed), got %+v", got)
	}
}

func TestResolveExemptionAbsentPageIsNotAnExemption(t *testing.T) {
	got := ResolveExemption(
		context.Background(),
		stubSubjectSource{found: false},
		"/vaults/private-personal",
		[]string{"Goal A"},
		exemptionTracked(),
	)
	if got.Reason != "" || len(got.Pages) != 0 {
		t.Fatalf("an absent page must not exempt, got %+v", got)
	}
}
