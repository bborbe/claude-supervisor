// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package parkevent

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// pageRestoreTimeout bounds putting a page's `defer_date` back after a fire that
// failed halfway.
const pageRestoreTimeout = 30 * time.Second

// TaskPage is the part of a task page the event wake decides on.
type TaskPage struct {
	// Name is the task title vault-cli resolved.
	Name string `json:"name"`
	// Vault is the vault the page lives in, as vault-cli reports it; empty when
	// the CLI answered without one, and then the caller's own vault applies.
	Vault string `json:"vault"`
	// Status is the page's task status, e.g. in_progress, hold, completed.
	Status string `json:"status"`
	// DeferDate is the page's `defer_date` as stored.
	DeferDate string `json:"defer_date"`
	// SessionID is the session recorded on the page, empty when none.
	SessionID string `json:"claude_session_id"`
}

// ReadTaskPage reads a task page from disk through vault-cli, so the answer is
// the page's current bytes and not an index's copy of them.
func ReadTaskPage(ctx context.Context, cli VaultCLI, task string, vault string) (TaskPage, error) {
	if !safePageName(task) {
		return TaskPage{}, errors.Errorf(ctx, "invalid task title %q", task)
	}
	args := []string{"task", "show", task, "--output", "json"}
	if vault != "" {
		args = append(args, "--vault", vault)
	}
	stdout, stderr, code, err := cli(ctx, args...)
	if err != nil {
		return TaskPage{}, errors.Wrapf(ctx, err, "read task '%s'", task)
	}
	if code != 0 {
		return TaskPage{}, errors.Errorf(ctx, "read task '%s' exited %d: %s", task, code, strings.TrimSpace(stderr))
	}
	var page TaskPage
	if err := json.Unmarshal([]byte(stdout), &page); err != nil {
		return TaskPage{}, errors.Wrapf(ctx, err, "decode task '%s'", task)
	}
	if page.Name == "" || page.Status == "" {
		return TaskPage{}, errors.Errorf(ctx, "task '%s' answered no name or status", task)
	}
	return page, nil
}

// FireRequest is one observed event to act on.
type FireRequest struct {
	// Watch is the record as it was when the event was probed.
	Watch *Watch
	// Event identifies the occurrence, e.g. `merged`. It is stored so the same
	// occurrence never fires this watch twice.
	Event string
	// VaultName resolves the vault the resume will open a task in.
	VaultName func(ctx context.Context, task string) (string, error)
	// Held returns an error when a session must not be woken, or when that could
	// not be read.
	Held func(ctx context.Context, sessionID string) error
}

// Fire makes a parked watch due because its event happened: it moves every
// member page's `defer_date` and the watch's re-check to now and stamps
// `fired_at`. It opens nothing — the due path does, with its own checks.
//
// Any doubt is an error and leaves the park as it was: a page on hold, a held
// session, a watch another process is writing, or a `defer_date` that is no longer
// the watch's re-check, which means someone moved it on purpose. A finished member
// is passed over; the wake needs at least one that is not.
//
// The pages are written first and restored when a later write fails. A process
// killed between the two writes restores nothing: the page is due, the watch is
// not fired, and every later probe refuses the moved `defer_date`. The watch's
// clock then wakes the task at its re-check.
func Fire(ctx context.Context, deps *Deps, request FireRequest) ([]TaskPage, error) {
	var pages []TaskPage
	slug := request.Watch.Slug
	err := deps.Store.WithTryLock(ctx, slug, func() error {
		record, err := deps.Store.Read(ctx, slug)
		if err != nil {
			return errors.Wrapf(ctx, err, "re-read watch %s", slug)
		}
		now := deps.Now()
		if !unchangedSince(record, request.Watch) || !IsFuture(record.RecheckAt, now) {
			return errors.Errorf(ctx, "watch %s changed since the probe", slug)
		}
		pages, err = wakeablePages(ctx, deps, record, request)
		if err != nil {
			return errors.Wrapf(ctx, err, "fire watch %s", slug)
		}
		previous := record.RecheckAt
		fired := Iso(now)
		for index, page := range pages {
			if err := unmovedPage(ctx, deps, request, page); err != nil {
				return restorePages(ctx, deps.VaultCLI, pages[:index], previous, err)
			}
			if err := setField(ctx, deps.VaultCLI, page.Name, "defer_date", fired, page.Vault); err != nil {
				// The failed write itself may have landed (a timeout), so it is
				// restored too.
				return restorePages(ctx, deps.VaultCLI, pages[:index+1], previous, err)
			}
		}
		record.RecheckAt, record.FiredAt, record.FiredEvent = fired, fired, request.Event
		if _, err := deps.Store.Write(ctx, slug, record); err != nil {
			return restorePages(ctx, deps.VaultCLI, pages, previous, err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return pages, nil
}

// restorePages puts the pages' `defer_date` back and returns cause, naming any
// page that could not be restored.
func restorePages(ctx context.Context, cli VaultCLI, pages []TaskPage, previous string, cause error) error {
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pageRestoreTimeout)
	defer cancel()
	failed := make([]string, 0, len(pages))
	for _, page := range pages {
		if err := setField(restoreCtx, cli, page.Name, "defer_date", previous, page.Vault); err != nil {
			failed = append(failed, page.Name)
		}
	}
	if len(failed) > 0 {
		return errors.Wrapf(ctx, cause, "defer_date not restored on %s", strings.Join(failed, ", "))
	}
	return errors.Wrap(ctx, cause, "fire undone")
}

// unchangedSince reports whether the stored watch is still the one that was
// probed: same event, same baseline, same re-check, not yet fired.
func unchangedSince(stored *Watch, probed *Watch) bool {
	if stored.WakeOn == nil || probed.WakeOn == nil || stored.FiredAt != "" {
		return false
	}
	return *stored.WakeOn == *probed.WakeOn && stored.RecheckAt == probed.RecheckAt
}

// wakeablePages reads every member task's page and returns the unfinished ones. It
// refuses unless all of those may be woken: one watch has one instant, so one
// member that must not wake holds the others.
func wakeablePages(
	ctx context.Context,
	deps *Deps,
	record *Watch,
	request FireRequest,
) ([]TaskPage, error) {
	finished := map[string]bool{}
	lastFinished := ""
	sessions := make([]string, 0, len(record.Sessions)+len(record.Tasks))
	tasks := memberTasks(record)
	if len(tasks) == 0 {
		return nil, errors.Errorf(ctx, "watch %s names no task to wake", record.Slug)
	}
	pages := make([]TaskPage, 0, len(tasks))
	for _, task := range tasks {
		page, err := memberPage(ctx, deps, request, task)
		if err != nil {
			return nil, err
		}
		if isFinished(page) {
			finished[task] = true
			lastFinished = "'" + task + "' is status " + page.Status
			continue
		}
		if strings.EqualFold(strings.TrimSpace(page.Status), "hold") {
			return nil, errors.Errorf(ctx, "'%s' is status %s", task, page.Status)
		}
		if err := sameInstant(ctx, page.DeferDate, record.RecheckAt); err != nil {
			return nil, errors.Wrapf(ctx, err, "'%s'", task)
		}
		sessions = append(sessions, page.SessionID)
		pages = append(pages, page)
	}
	if len(pages) == 0 {
		return nil, errors.Errorf(ctx, "no unfinished task on watch %s: %s", record.Slug, lastFinished)
	}
	for _, session := range record.Sessions {
		if !finished[record.Tasks[session]] {
			sessions = append(sessions, session)
		}
	}
	for _, session := range sessions {
		if session == "" {
			continue
		}
		if err := request.Held(ctx, session); err != nil {
			return nil, errors.Wrapf(ctx, err, "session %s", truncate(session))
		}
	}
	return pages, nil
}

// memberPage reads one member task's page in the vault the resume would open it in.
func memberPage(ctx context.Context, deps *Deps, request FireRequest, task string) (TaskPage, error) {
	vault, err := request.VaultName(ctx, task)
	if err != nil {
		return TaskPage{}, errors.Wrapf(ctx, err, "resolve vault of '%s'", task)
	}
	page, err := ReadTaskPage(ctx, deps.VaultCLI, task, vault)
	if err != nil {
		return TaskPage{}, err
	}
	if page.Name != task {
		return TaskPage{}, errors.Errorf(ctx, "'%s' resolved to another page '%s'", task, page.Name)
	}
	page.Vault = vault
	return page, nil
}

// unmovedPage re-reads a page just before it is written and refuses one that was
// edited while the other members and the session holds were read.
func unmovedPage(ctx context.Context, deps *Deps, request FireRequest, checked TaskPage) error {
	page, err := memberPage(ctx, deps, request, checked.Name)
	if err != nil {
		return err
	}
	if page.Status != checked.Status {
		return errors.Errorf(ctx, "'%s' became status %s", page.Name, page.Status)
	}
	return errors.Wrapf(ctx, sameInstant(ctx, page.DeferDate, checked.DeferDate), "'%s'", page.Name)
}

// isFinished reports a page no wake applies to any more.
func isFinished(page TaskPage) bool {
	switch strings.ToLower(strings.TrimSpace(page.Status)) {
	case "completed", "aborted":
		return true
	default:
		return false
	}
}

// sameInstant refuses a page `defer_date` that does not name the re-check's
// instant. The two are compared as instants: vault-cli rewrites the text.
func sameInstant(ctx context.Context, deferDate string, recheckAt string) error {
	recheck, err := ParseInstant(recheckAt, "recheck_at")
	if err != nil {
		return err
	}
	deferred, err := ParseInstant(deferDate, "defer_date")
	if err != nil {
		return errors.Wrap(ctx, err, "no comparable defer_date")
	}
	if !deferred.Truncate(time.Second).Equal(recheck.Truncate(time.Second)) {
		return errors.Errorf(ctx, "defer_date %s is not the watch's re-check %s", deferDate, recheckAt)
	}
	return nil
}

// memberTasks returns the watch's distinct task names, sorted.
func memberTasks(record *Watch) []string {
	seen := map[string]struct{}{}
	tasks := make([]string, 0, len(record.Tasks))
	for _, task := range record.Tasks {
		if _, ok := seen[task]; ok || task == "" {
			continue
		}
		seen[task] = struct{}{}
		tasks = append(tasks, task)
	}
	sort.Strings(tasks)
	return tasks
}

// AwaitingResume reports whether a fired watch has not been resumed yet, and when
// it fired. The due path re-parks a watch as it resumes the task, which moves the
// re-check away from the fire instant.
func (w *Watch) AwaitingResume() (time.Time, bool) {
	if w.FiredAt == "" {
		return time.Time{}, false
	}
	fired, err := ParseInstant(w.FiredAt, "fired_at")
	if err != nil {
		return time.Time{}, false
	}
	recheck, err := ParseInstant(w.RecheckAt, "recheck_at")
	if err != nil {
		return time.Time{}, false
	}
	return fired, fired.Equal(recheck)
}
