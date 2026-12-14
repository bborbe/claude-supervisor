// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"os"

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
	branch, members, err := ResolveSubject(ctx, s.cfg.SubjectPages, s.cfg.Vault, subject)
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
func ResolveSubject(ctx context.Context, subjects SubjectSource, vault, subject string) (
	branch string, members []string, err error,
) {
	// The subject is still refused before it reaches a path, even though no path
	// is joined from it any more: it becomes a page path on the next line, and a
	// `../` in it would address a page outside the vault just as surely.
	if err := RefuseUnsafeSubject(ctx, subject); err != nil {
		return "", nil, err
	}
	if subjects == nil {
		return "", nil, errors.Wrapf(ctx, ErrNoSubjectSource, "resolve subject %q", subject)
	}
	// ⚠️ Existence comes from the index's own listings, not from a stat on
	// `24 Goals/<subject>.md` and `23 Topics/<subject>.md`. Two consequences, both
	// wanted: no vault path is opened or stat-ed to answer "does this page exist",
	// and `page_type` no longer has to be read to tell a topic from a goal — the
	// kind the listing came from already says which it is.
	goals, err := subjects.ListSubjects(ctx, vault, SubjectKindGoal)
	if err != nil {
		return "", nil, errors.Wrapf(ctx, err, "list goals of %s", vault)
	}
	topics, err := subjects.ListSubjects(ctx, vault, SubjectKindTopic)
	if err != nil {
		return "", nil, errors.Wrapf(ctx, err, "list topics of %s", vault)
	}
	isGoal, isTopic := containsName(goals, subject), containsName(topics, subject)
	if isGoal && isTopic {
		return "", nil, errors.Errorf(ctx,
			"ambiguous subject: both %q and %q resolve",
			"24 Goals/"+subject+".md", "23 Topics/"+subject+".md")
	}
	if isGoal {
		return "goal", []string{subject}, nil
	}
	if isTopic {
		// The page is read ONCE and the members come from the index's own parse of
		// its `## Goals` section. The kind the listing came from already says this
		// is a topic, so `page_type` is not consulted and no fence is split here.
		doc, found, err := subjects.Page(ctx, vault, "23 Topics/"+subject+".md")
		if err != nil {
			return "", nil, errors.Wrapf(ctx, err, "read topic page %q", subject)
		}
		if !found {
			return "", nil, errors.Errorf(ctx, "no topic page for %q", subject)
		}
		// The index answers an empty list for a topic that declares nothing, which
		// collapses "no `## Goals` section" into "a section with no items". The
		// section's absence stays a refusal: a topic page that never declared
		// membership is a page the sweep cannot classify, and reading it as a
		// subject with zero members would render an empty table as if it were a
		// result.
		if !goalsHeaderRe.MatchString(doc.Body) {
			return "", nil, errors.Errorf(ctx, "no `## Goals` section in the topic page")
		}
		return "topic", doc.Members, nil
	}
	return "", nil, errors.Errorf(ctx,
		"no subject page for %q in 24 Goals/ or 23 Topics/", subject)
}

// containsName reports whether a listing holds the name.
func containsName(names []string, name string) bool {
	for _, candidate := range names {
		if candidate == name {
			return true
		}
	}
	return false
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
