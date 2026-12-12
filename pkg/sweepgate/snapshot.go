// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"os"
	"path/filepath"
	"sort"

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
	branch, members, err := ResolveSubject(ctx, s.cfg.Vault, subject)
	if err != nil {
		return Snapshot{}, err
	}
	tasks, err := ResolveTracked(ctx, s.cfg.Tasks, s.cfg.Vault, members)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Branch: branch, Members: members, Tasks: tasks}, nil
}

// ResolveSubject resolves a subject to its branch and members.
//
// A goal resolves by folder alone. A topic additionally requires `page_type:
// topic`. Both-match and no-match are refusals, never a silent preference.
func ResolveSubject(ctx context.Context, vault, subject string) (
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
	// ⚠️ The topic page is read ONCE and both answers come from that one read: its
	// `page_type` decides whether it is a topic at all, and its `## Goals` section
	// is the member list. Reading it twice was the shape before — a `pageTypeOf`
	// call and a `DeclaredMembers` call over the same bytes — and on a page read
	// per subject per tick that is the one cost this function can still avoid.
	//
	// The body read stays on disk: vault-api serves a body only for
	// `GET /api/v1/tasks/{id}`, so a topic's `## Goals` section has no index
	// source yet. That residual is named in the task's SC1.
	topicText, topicErr := readOptionalErr(topicPath)
	isTopic := topicErr == nil && pageTypeOfText(topicText) == "topic"
	if isGoal && isTopic {
		return "", nil, errors.Errorf(ctx,
			"ambiguous subject: both %s and %s resolve", goalPath, topicPath)
	}
	if isGoal {
		return "goal", []string{subject}, nil
	}
	if isTopic {
		members, err := declaredMembersFrom(topicText)
		if err != nil {
			return "", nil, err
		}
		return "topic", members, nil
	}
	return "", nil, errors.Errorf(ctx,
		"no subject page for %q in 24 Goals/ or 23 Topics/", subject)
}

// readOptionalErr reads a page, reporting a read failure rather than swallowing
// it: the caller is deciding whether the page exists, and "unreadable" must not
// be answered as "absent" without the caller knowing.
func readOptionalErr(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// pageTypeOfText returns a page's `page_type:` from text already read.
func pageTypeOfText(text string) string {
	fm, ok := SplitFrontmatter(text)
	if !ok {
		return ""
	}
	return FMScalar(fm, "page_type")
}

// ResolveTracked resolves the members to the tracked task set.
//
// A member is a goal (admits tasks whose `goals:` name it) or a task name declared
// directly. Results are sorted by name. An unreadable index is an error, never an
// empty set: "no tasks" and "cannot read the tasks" are opposite answers, and the
// second one must skip the tick rather than render a frame over nothing.
func ResolveTracked(ctx context.Context, tasks TaskSource, vault string, members []string) ([]Task, error) {
	if tasks == nil {
		return nil, errors.Wrapf(ctx, ErrNoTaskSource, "resolve tracked tasks of %s", vault)
	}
	rows, err := tasks.ListTasks(ctx, vault)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "list tasks of %s", vault)
	}
	memberSet := make(map[string]bool, len(members))
	for _, member := range members {
		memberSet[member] = true
	}
	tracked := make([]Task, 0)
	for _, shallow := range rows {
		if err := ctx.Err(); err != nil {
			return nil, errors.Wrapf(ctx, err, "resolve tracked tasks of %s abandoned", vault)
		}
		// ⚠️ Admit on the shallow row alone, then read the body only for the rows
		// this subject actually tracks. `admits` reads Name and Goals, both of
		// which the list projection carries, so a row that is not admitted never
		// costs a page read. On a vault of ~15,000 task pages that is the
		// difference between reading every body and reading the handful a subject
		// declares.
		if !admits(memberSet, shallow) {
			continue
		}
		// ⚠️ A row that already carries the body-derived fields needs no fetch.
		// That is the whole point of serving them on the list: one request for the
		// vault instead of one per admitted row. The flag is what decides, not the
		// values — an empty ProgressHash is a real hash and an empty Met would be
		// read as "no checkboxes", so inferring completeness from them would fetch
		// bodies forever on a vault of empty pages.
		if shallow.BodyDerived {
			tracked = append(tracked, shallow)
			continue
		}
		task, found, err := tasks.TaskByID(ctx, vault, shallow)
		if err != nil {
			return nil, errors.Wrapf(ctx, err, "read tracked task %s", shallow.Name)
		}
		if !found {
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
