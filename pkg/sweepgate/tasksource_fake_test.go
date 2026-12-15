// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bborbe/errors"
)

// diskTaskSource is a TaskSource backed by the fixture vault's own files.
//
// It exists so the package's behaviour tests keep exercising the REAL parser
// against a REAL vault: the source seam is what moved, not the parsing. It
// deliberately calls ReadTaskShallow and ReadTask — the same functions the
// production reader used — so a parity test comparing this source against the
// index source compares two readers of one page, not two guesses about one.
//
// ⚠️ It lives in this package's TEST files only, and pkg/sweepgatetest carries
// the copy other packages use. A non-test disk reader here would be the very
// read the conversion removes, and the probe that proves it would match the
// helper.
//
// It stores the page PATH in Task.ID, because a fixture has no index ids and the
// path is the one handle that addresses the same page.
type diskTaskSource struct{}

// ListTasks lists the vault's `25 Tasks/` and reads each page's frontmatter.
//
// An unreadable directory is an ERROR, not an empty set: the seam carries one
// answer, and the fail-closed one is what the index source must also produce.
func (diskTaskSource) ListTasks(ctx context.Context, vault string) ([]Task, error) {
	tasksDir := filepath.Join(vault, "25 Tasks")
	entries, err := os.ReadDir(tasksDir)
	if err != nil {
		return nil, err
	}
	tasks := make([]Task, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		path := filepath.Join(tasksDir, entry.Name())
		task, ok, err := ReadTaskShallow(ctx, path)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		task.ID = path
		tasks = append(tasks, task)
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].Name < tasks[j].Name })
	return tasks, nil
}

// TaskByID reads the page the shallow row's id addresses.
func (diskTaskSource) TaskByID(ctx context.Context, _ string, shallow Task) (Task, bool, error) {
	return ReadTask(ctx, shallow.ID)
}

// diskSubjectSource is a SubjectSource backed by the fixture vault's folders.
type diskSubjectSource struct{}

// ListSubjects lists the vault's goal or topic folder.
func (diskSubjectSource) ListSubjects(_ context.Context, vault, kind string) ([]string, error) {
	folder := "24 Goals"
	if kind == SubjectKindTopic {
		folder = "23 Topics"
	}
	entries, err := os.ReadDir(filepath.Join(vault, folder))
	if err != nil {
		// A vault with no `23 Topics/` folder has no topics; that is an empty
		// list, not a fault. The index source keeps erroring on an unreachable
		// service, because there the answer genuinely is unknown.
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		names = append(names, strings.TrimSuffix(entry.Name(), ".md"))
	}
	return names, nil
}

// Page reads one page from the fixture vault into the served document shape.
func (diskSubjectSource) Page(
	_ context.Context, vault, relPath string,
) (PageDocument, bool, error) {
	return ReadDiskPage(vault, relPath)
}

// withDiskSources fills the two index seams with fixture-backed readers.
func withDiskSources(cfg Config) Config {
	if cfg.Tasks == nil {
		cfg.Tasks = diskTaskSource{}
	}
	if cfg.SubjectPages == nil {
		cfg.SubjectPages = diskSubjectSource{}
	}
	return cfg
}

// stubTaskSource is a TaskSource whose rows and pages the test controls.
//
// It is the source SC2's parity test and SC3's fail-closed test drive: the row
// set is whatever the test says, and the error is whatever the test says, with no
// vault on disk. A page is returned only for an id the test registered, so a
// source that reads the wrong id fails loudly instead of returning a zero Task.
type stubTaskSource struct {
	rows      []Task
	pages     map[string]TaskPage
	err       error
	listCalls int
	pageCalls int
	// indexAgeSeconds is the staleness the fake reports. It is an INPUT the test
	// controls, which is what lets SC7 assert that the row set does not depend on
	// it without a vault-api restart and without an aged fixture on disk.
	indexAgeSeconds int
}

func (s *stubTaskSource) ListTasks(_ context.Context, _ string) ([]Task, error) {
	s.listCalls++
	if s.err != nil {
		return nil, s.err
	}
	out := make([]Task, len(s.rows))
	copy(out, s.rows)
	return out, nil
}

func (s *stubTaskSource) TaskByID(
	_ context.Context,
	_ string,
	shallow Task,
) (Task, bool, error) {
	s.pageCalls++
	if s.err != nil {
		return Task{}, false, s.err
	}
	page, ok := s.pages[shallow.ID]
	if !ok {
		return Task{}, false, nil
	}
	return TaskFromPage(shallow.Name, page.Frontmatter, page.Body, shallow.Mtime), true, nil
}

// declaredMembersFromFile reads a topic page and returns its declared members.
//
// The production path never does this: ResolveSubject takes the members the index
// parsed. The helper exists so a test can seed an expectation from the same
// fixture without reopening a disk reader in the package.
func declaredMembersFromFile(path string) ([]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	text := string(raw)
	// Mirror ResolveSubject's refusal: a page with no `## Goals` section cannot
	// be classified, and the index answers an empty list rather than an error.
	if !goalsHeaderRe.MatchString(text) {
		return nil, errors.Errorf(context.Background(), "no `## Goals` section in the topic page")
	}
	return membersOfBody(text), nil
}
