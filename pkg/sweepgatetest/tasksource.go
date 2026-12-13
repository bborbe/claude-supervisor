// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package sweepgatetest provides filesystem-backed implementations of the
// sweep gate's read seams, for tests.
//
// It exists so a test can point the gate at a fixture vault without the
// production package carrying a disk reader it must not have. The conversion's
// whole point is that `pkg/sweepgate` opens no vault page outside tests, so a
// disk-backed source in the package itself would reintroduce exactly the read
// the conversion removes — and the probe that proves it would match the test
// helper.
//
// ⚠️ Nothing here is a production path. The daemon wires the vault-api sources
// from package pkg.
package sweepgatetest

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// DiskTaskSource reads a vault's task rows from `25 Tasks/` on disk.
//
// It parses with sweepgate's own readers, so a parity test comparing it against
// the index source compares two readers of one page rather than two guesses
// about one.
type DiskTaskSource struct{}

// ListTasks lists the vault's `25 Tasks/` and reads each page's frontmatter.
//
// An unreadable directory is an ERROR: the seam carries one answer, and the
// fail-closed one is what the index source must also produce.
func (DiskTaskSource) ListTasks(ctx context.Context, vault string) ([]sweepgate.Task, error) {
	tasksDir := filepath.Join(vault, "25 Tasks")
	entries, err := os.ReadDir(tasksDir)
	if err != nil {
		return nil, err
	}
	tasks := make([]sweepgate.Task, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		path := filepath.Join(tasksDir, entry.Name())
		task, ok, err := sweepgate.ReadTaskShallow(ctx, path)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		// The path is the id: a fixture has no index ids, and the path is the one
		// handle that addresses the same page.
		task.ID = path
		tasks = append(tasks, task)
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].Name < tasks[j].Name })
	return tasks, nil
}

// TaskByID reads the page the shallow row's id addresses.
func (DiskTaskSource) TaskByID(
	ctx context.Context,
	_ string,
	shallow sweepgate.Task,
) (sweepgate.Task, bool, error) {
	return sweepgate.ReadTask(ctx, shallow.ID)
}

// DiskSubjectSource lists a vault's goal and topic folders.
type DiskSubjectSource struct{}

// ListSubjects lists the vault's goal or topic folder.
func (DiskSubjectSource) ListSubjects(_ context.Context, vault, kind string) ([]string, error) {
	folder := "24 Goals"
	if kind == sweepgate.SubjectKindTopic {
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

// Page reads one page's raw markdown from disk.
func (DiskSubjectSource) Page(
	_ context.Context,
	vault, relPath string,
) (string, bool, error) {
	raw, err := os.ReadFile(filepath.Join(vault, filepath.FromSlash(relPath)))
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, err
	}
	return string(raw), true, nil
}

// WithDiskSources fills the two index seams with fixture-backed readers.
//
// Tests build Configs for the behaviour they exercise, and a Config with no
// source fails closed by design. Filling them here keeps a test pointed at the
// fixture vault it was written for, instead of teaching every test about a seam
// it does not exercise.
func WithDiskSources(cfg sweepgate.Config) sweepgate.Config {
	if cfg.Tasks == nil {
		cfg.Tasks = DiskTaskSource{}
	}
	if cfg.SubjectPages == nil {
		cfg.SubjectPages = DiskSubjectSource{}
	}
	return cfg
}
