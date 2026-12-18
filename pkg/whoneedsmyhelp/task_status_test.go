// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package whoneedsmyhelp

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/bborbe/claude-supervisor/pkg"
)

// fakeTaskRowClient answers the task projection the anchored-task status lookup
// reads.
type fakeTaskRowClient struct {
	rows   []pkg.VaultAPIRow
	err    error
	calls  int
	fields []string
}

func (f *fakeTaskRowClient) List(context.Context, string) ([]pkg.VaultAPIRow, error) {
	return nil, nil
}

func (f *fakeTaskRowClient) ListAll(context.Context, string) ([]pkg.VaultAPIRow, error) {
	return nil, nil
}

func (f *fakeTaskRowClient) ListFields(
	_ context.Context,
	_ string,
	fields []string,
) ([]pkg.VaultAPIRow, error) {
	f.calls++
	f.fields = fields
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

func (f *fakeTaskRowClient) ListRunning(context.Context, string) ([]pkg.VaultAPIRow, error) {
	return nil, nil
}

func (f *fakeTaskRowClient) Page(
	context.Context,
	string,
	string,
	string,
) (pkg.VaultAPIPage, error) {
	return pkg.VaultAPIPage{}, nil
}

func closerRecord(t *testing.T, closer string) Record {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "s1.jsonl")
	line := `{"type":"assistant","message":{"content":[{"type":"text","text":"` +
		closer + `"}]}}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	return Record{SessionID: "s1", Transcript: path}
}

const someTaskCloser = "📌 Task: [Some Task](obsidian://open?vault=V&file=25%20Tasks%2FSome%20Task)"

func TestTaskStatusFromCloserReadsVaultAPIRows(t *testing.T) {
	e := testEngine(t)
	client := &fakeTaskRowClient{rows: []pkg.VaultAPIRow{
		{Vault: "V", Path: "25 Tasks/Some Task.md", Title: "Some Task", Status: "completed"},
	}}
	e.cfg.VaultAPI = client
	rec := closerRecord(t, someTaskCloser)
	got := e.taskStatusFromCloser(context.Background(), rec)
	if got == nil || *got != "completed" {
		t.Fatalf("got %v, want completed", got)
	}
	if client.calls != 1 {
		t.Fatalf("expected one rows read, got %d", client.calls)
	}
}

func TestTaskStatusFromCloserClientWinsOverDisk(t *testing.T) {
	e := testEngine(t)
	// The page on disk says in_progress while the index row says completed; the
	// client's answer must win.
	diskPage := filepath.Join(e.cfg.ObsidianRoot, "V", "25 Tasks", "Some Task.md")
	if err := os.MkdirAll(filepath.Dir(diskPage), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(diskPage, []byte("---\nstatus: in_progress\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	client := &fakeTaskRowClient{rows: []pkg.VaultAPIRow{
		{Vault: "V", Path: "25 Tasks/Some Task.md", Title: "Some Task", Status: "completed"},
	}}
	e.cfg.VaultAPI = client
	rec := closerRecord(t, someTaskCloser)
	got := e.taskStatusFromCloser(context.Background(), rec)
	if got == nil || *got != "completed" {
		t.Fatalf("got %v, want completed", got)
	}
}

func TestTaskStatusFromCloserOutageKeepsGateOpen(t *testing.T) {
	e := testEngine(t)
	client := &fakeTaskRowClient{err: pkg.ErrVaultAPIUnavailable}
	e.cfg.VaultAPI = client
	rec := closerRecord(t, someTaskCloser)
	if got := e.taskStatusFromCloser(context.Background(), rec); got != nil {
		t.Fatalf("got %q, want nil on an outage", *got)
	}
	if client.calls != 1 {
		t.Fatalf("expected one rows read, got %d", client.calls)
	}
}

func TestTaskStatusFromCloserZeroRowsAnswersNil(t *testing.T) {
	e := testEngine(t)
	client := &fakeTaskRowClient{}
	e.cfg.VaultAPI = client
	rec := closerRecord(t, someTaskCloser)
	if got := e.taskStatusFromCloser(context.Background(), rec); got != nil {
		t.Fatalf("got %q, want nil on zero rows", *got)
	}
}

func TestTaskStatusFromCloserNoLinkSkipsTheRead(t *testing.T) {
	e := testEngine(t)
	client := &fakeTaskRowClient{rows: []pkg.VaultAPIRow{
		{Vault: "V", Path: "25 Tasks/Some Task.md", Title: "Some Task", Status: "completed"},
	}}
	e.cfg.VaultAPI = client
	rec := closerRecord(t, "nothing to see")
	if got := e.taskStatusFromCloser(context.Background(), rec); got != nil {
		t.Fatalf("got %q, want nil with no link", *got)
	}
	if client.calls != 0 {
		t.Fatalf("expected no rows read without a link, got %d", client.calls)
	}
}
