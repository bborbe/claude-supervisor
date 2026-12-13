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

// Snapshot is one subject resolved to its tracked set.
type Snapshot struct {
	Branch  string
	Members []string
	Tasks   []Task
}

// Snapshotter resolves a subject into its tracked set.
type Snapshotter interface {
	Snapshot(ctx context.Context, subject string) (Snapshot, error)
}

// NewVaultSnapshotter composes subject resolution and tracked-set resolution.
func NewVaultSnapshotter(cfg Config) Snapshotter {
	return &vaultSnapshotter{cfg: cfg}
}

type vaultSnapshotter struct {
	cfg Config
}

// Snapshot resolves one subject against the configured vault.
func (s *vaultSnapshotter) Snapshot(ctx context.Context, subject string) (Snapshot, error) {
	branch, members, err := ResolveSubject(ctx, s.cfg.Pages, s.cfg.Vault, subject)
	if err != nil {
		return Snapshot{}, err
	}
	tasks, err := ResolveTracked(ctx, s.cfg.Vault, members)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Branch: branch, Members: members, Tasks: tasks}, nil
}

// ResolveSubject resolves a subject to its branch and members.
//
// A goal resolves by folder alone. A topic additionally requires `page_type:
// topic`. Both-match and no-match are refusals, never a silent preference.
//
// The two `fileExists` stats stay on disk on purpose: a stat names which branch a
// subject is, and asking vault-api for a page to learn whether one exists would
// turn a miss into an outage. Everything the pages *contain* — `page_type` and
// the declared members — is read through the injected reader.
func ResolveSubject(ctx context.Context, pages PageReader, vault, subject string) (
	branch string, members []string, err error,
) {
	// The subject is joined straight into a vault path and then STAT-ED and READ,
	// so an unvalidated one is a file-read oracle outside the vault. Slug refuses
	// this shape for state-dir paths; the same refusal belongs here.
	if err := RefuseUnsafeSubject(ctx, subject); err != nil {
		return "", nil, err
	}
	goalPath := filepath.Join(vault, "24 Goals", subject+".md")
	topicPath := filepath.Join(vault, "23 Topics", subject+".md")
	isGoal := fileExists(goalPath)
	isTopic := fileExists(topicPath) && pageTypeOf(ctx, pages, subject) == "topic"
	if isGoal && isTopic {
		return "", nil, errors.Errorf(ctx,
			"ambiguous subject: both %s and %s resolve", goalPath, topicPath)
	}
	if isGoal {
		return "goal", []string{subject}, nil
	}
	if isTopic {
		members, err := DeclaredMembers(ctx, pages, subject)
		if err != nil {
			return "", nil, err
		}
		return "topic", members, nil
	}
	return "", nil, errors.Errorf(ctx,
		"no subject page for %q in 24 Goals/ or 23 Topics/", subject)
}

// ResolveTracked resolves the members to the tracked task set.
//
// A member is a goal (admits tasks whose `goals:` name it) or a task name declared
// directly. Results are sorted by name. An unreadable `25 Tasks/` yields an empty
// set with a nil error.
func ResolveTracked(ctx context.Context, vault string, members []string) ([]Task, error) {
	tasksDir := filepath.Join(vault, "25 Tasks")
	entries, err := os.ReadDir(tasksDir)
	if err != nil {
		return []Task{}, nil
	}
	memberSet := make(map[string]bool, len(members))
	for _, member := range members {
		memberSet[member] = true
	}
	tracked := make([]Task, 0)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		path := filepath.Join(tasksDir, entry.Name())
		// ⚠️ Admit on the frontmatter alone, then read the body only for the pages
		// this subject actually tracks. `admits` reads Name and Goals, both of
		// which the frontmatter carries, so the body of a page that is not
		// admitted is never read. On a vault of ~14,000 task pages that is the
		// difference between reading ~200 MB and a few MB per subject, and it is
		// the cost this scan was measured spending most of its time on.
		shallow, ok, err := ReadTaskShallow(ctx, path)
		if err != nil {
			return nil, err
		}
		if !ok || !admits(memberSet, shallow) {
			continue
		}
		task, ok, err := ReadTask(ctx, path)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		tracked = append(tracked, task)
	}
	sort.Slice(tracked, func(i, j int) bool { return tracked[i].Name < tracked[j].Name })
	return tracked, nil
}

// admits is the tracked-set admission rule: the task is itself a declared member,
// or one of its `goals:` is. It is the single home of the rule, shared by
// ResolveTracked and the one-scan-per-vault path in SharedReads.
func admits(memberSet map[string]bool, task Task) bool {
	return memberSet[task.Name] || intersects(memberSet, task.Goals)
}

// pageTypeOf returns the page's `page_type:` frontmatter value, or "".
//
// Read through vault-api rather than from disk: ResolveSubject reaches this on
// every topic sweep, so while it opened the file no sweep could report a clean
// read set.
func pageTypeOf(ctx context.Context, pages PageReader, subject string) string {
	if pages == nil {
		return ""
	}
	doc, err := pages.Page(ctx, "topic", subject)
	if err != nil {
		return ""
	}
	return scalarString(doc.Frontmatter["page_type"])
}

// fileExists reports whether a path exists, treating any error as absent.
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// intersects reports whether any value is in the set.
func intersects(set map[string]bool, values []string) bool {
	for _, value := range values {
		if set[value] {
			return true
		}
	}
	return false
}
