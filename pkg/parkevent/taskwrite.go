// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package parkevent

import (
	"context"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// VaultCLI runs `vault-cli` with the given arguments.
type VaultCLI func(ctx context.Context, args ...string) (stdout string, stderr string, code int, err error)

// setField writes one frontmatter field through `vault-cli task set`.
//
// Frontmatter is written through the CLI, never by editing the file: the vault
// owns its own frontmatter, and an unattended writer that bypasses the CLI is how
// a page ends up with a key no reader expects.
func setField(ctx context.Context, cli VaultCLI, task string, field string, value string, vault string) error {
	args := []string{"task", "set", task, field, value}
	if vault != "" {
		args = append(args, "--vault", vault)
	}
	stdout, stderr, code, err := cli(ctx, args...)
	if err != nil {
		return errors.Wrap(ctx, err, "run vault-cli task set "+field)
	}
	if code != 0 {
		detail := strings.TrimSpace(stderr)
		if detail == "" {
			detail = strings.TrimSpace(stdout)
		}
		if detail == "" {
			detail = "vault-cli failed"
		}
		return errors.New(ctx, "could not write "+field+" on '"+task+"': "+detail)
	}
	return nil
}

// writeParkRecord writes the `later (on …)` line the fleet round reads as the
// park's record to the task's log file through `vault-cli log append`. The log
// is append-only: a re-park appends a newer dated line, and the reader takes the
// last one. The page's `# Progress` section is never written.
func writeParkRecord(
	ctx context.Context,
	cli VaultCLI,
	task string,
	key string,
	action string,
	vault string,
) error {
	return appendLogEntry(ctx, cli, task, RecordText(key, action), vault)
}

// appendLogEntry writes one dated entry to the page's log file through
// `vault-cli log append`, which dates the entry and adds the page's
// `Log: [[<page> Log]]` link line when missing.
func appendLogEntry(ctx context.Context, cli VaultCLI, page, text, vault string) error {
	args := []string{"log", "append", page, "--text", text}
	if vault != "" {
		args = append(args, "--vault", vault)
	}
	stdout, stderr, code, err := cli(ctx, args...)
	if err != nil {
		return errors.Wrap(ctx, err, "run vault-cli log append on '"+page+"'")
	}
	if code != 0 {
		detail := strings.TrimSpace(stderr)
		if detail == "" {
			detail = strings.TrimSpace(stdout)
		}
		if detail == "" {
			detail = "vault-cli failed"
		}
		return errors.New(ctx, "could not write the log entry on '"+page+"': "+detail)
	}
	return nil
}

// writeTaskKey records the event key, the re-check instant and the park's own
// record.
//
// `defer_date` carries the full instant, not a bare date: the readers honour the
// time of day, so this is the field that actually resurfaces the row at the right
// moment. The event key rides alongside so a restarted round re-derives the watch
// from disk instead of arming a second one.
func writeTaskKey(
	ctx context.Context,
	cli VaultCLI,
	task string,
	record *Watch,
	key string,
	vault string,
	action string,
	now time.Time,
) error {
	recheck := record.RecheckAt
	if err := setField(ctx, cli, task, "park_event", parkEventField(record, key), vault); err != nil {
		return err
	}
	if err := setField(ctx, cli, task, "defer_date", recheck, vault); err != nil {
		return err
	}
	if !IsFuture(recheck, now) {
		return nil
	}
	if action == "" {
		action = DefaultAction(recheck)
	}
	return writeParkRecord(ctx, cli, task, key, action, vault)
}

// advanceMembers moves EVERY member's `defer_date` forward on a re-park.
//
// A watch with several members is the case this store exists for. Advancing only
// the `--task` given to the re-register leaves the peers holding a past
// `defer_date`, and a past defer is not "deferred" — it falls through to
// `resume`, so those peers are resumed into a wait that has not fired. The watch
// is counted once; the clock moves for all of it.
func advanceMembers(
	ctx context.Context,
	cli VaultCLI,
	record *Watch,
	key string,
	recheck string,
	vault string,
	skip string,
	action string,
	now time.Time,
) ([]string, error) {
	seen := map[string]struct{}{}
	names := make([]string, 0, len(record.Tasks))
	for _, task := range record.Tasks {
		if task == "" {
			continue
		}
		if _, ok := seen[task]; ok {
			continue
		}
		seen[task] = struct{}{}
		names = append(names, task)
	}
	sortStrings(names)
	moved := make([]string, 0, len(names))
	for _, task := range names {
		if task == skip {
			continue
		}
		if err := setField(ctx, cli, task, "defer_date", recheck, vault); err != nil {
			return moved, err
		}
		if key != "" && IsFuture(recheck, now) {
			effective := action
			if effective == "" {
				effective = DefaultAction(recheck)
			}
			if err := writeParkRecord(ctx, cli, task, key, effective, vault); err != nil {
				return moved, err
			}
		}
		moved = append(moved, task)
	}
	return moved, nil
}

// followEarlierRecheck moves the peers' pages to a re-check a joining session
// brought forward on a watch that wakes on an event. Fire refuses a page whose
// `defer_date` is not the watch's re-check, so a page left behind would block it.
//
// A page that no longer carries the previous re-check was moved on purpose, or is
// finished, and is left alone. A page that cannot be written is named, not an
// error: the caller's own park is already registered.
func followEarlierRecheck(
	ctx context.Context,
	deps *Deps,
	record *Watch,
	previous string,
	vault string,
	skip string,
) (moved []string, notMoved []string) {
	for _, task := range memberTasks(record) {
		if task == skip {
			continue
		}
		if err := followPage(ctx, deps, record, previous, vault, task); err != nil {
			notMoved = append(notMoved, task+" ("+strings.Join(strings.Fields(err.Error()), " ")+")")
			continue
		}
		moved = append(moved, task)
	}
	return moved, notMoved
}

func followPage(ctx context.Context, deps *Deps, record *Watch, previous string, vault string, task string) error {
	page, err := ReadTaskPage(ctx, deps.VaultCLI, task, vault)
	if err != nil {
		return errors.Wrapf(ctx, err, "read page of '%s'", task)
	}
	if page.Name != task {
		return errors.Errorf(ctx, "'%s' resolved to another page '%s'", task, page.Name)
	}
	if isFinished(page) {
		return errors.Errorf(ctx, "status %s", page.Status)
	}
	if err := sameInstant(ctx, page.DeferDate, previous); err != nil {
		return errors.Wrapf(ctx, err, "page of '%s'", task)
	}
	if err := setField(ctx, deps.VaultCLI, task, "defer_date", record.RecheckAt, vault); err != nil {
		return errors.Wrapf(ctx, err, "move page of '%s'", task)
	}
	if !IsFuture(record.RecheckAt, deps.Now()) {
		return nil
	}
	return writeParkRecord(ctx, deps.VaultCLI, task, record.Event, DefaultAction(record.RecheckAt), vault)
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}
