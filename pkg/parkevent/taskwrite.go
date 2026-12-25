// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package parkevent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// progressHeading matches the `# Progress` section at ANY heading level, because
// the vault is not uniform: `# Progress` is the template's, and a large minority
// of pages carry `## Progress` instead. Appending a new `# Progress` to one of
// those would leave the page with two Progress sections — the record still found
// by the reader's grep, and the page wrong to a human.
var (
	progressHeadingPattern = regexp.MustCompile(`^(#{1,6})[ \t]+Progress[ \t]*$`)
	headingLevelPattern    = regexp.MustCompile(`^(#{1,6})[ \t]+\S`)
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

// taskFilePath resolves the task's own page, as the CLI that owns the vault
// resolves it.
//
// `vault-cli task show --output json` reports `file_path` for exactly the vault
// the frontmatter write targets, so the record lands in the same page as the
// `defer_date`. Resolving it independently — walking a configured `tasks_dir` by
// hand — is how a record ends up in one vault while the defer it describes lands
// in another, which reads as a task with no record at all.
func taskFilePath(ctx context.Context, cli VaultCLI, task string, vault string) (string, error) {
	args := []string{"task", "show", task, "--output", "json"}
	if vault != "" {
		args = append(args, "--vault", vault)
	}
	stdout, stderr, code, err := cli(ctx, args...)
	if err != nil {
		return "", errors.Wrap(ctx, err, "run vault-cli task show")
	}
	if code != 0 {
		detail := strings.TrimSpace(stderr)
		if detail == "" {
			detail = strings.TrimSpace(stdout)
		}
		if detail == "" {
			detail = "vault-cli failed"
		}
		return "", errors.New(ctx, "could not resolve the file for task '"+task+"': "+detail)
	}
	var payload struct {
		FilePath string `json:"file_path"`
	}
	if unmarshalErr := json.Unmarshal([]byte(stdout), &payload); unmarshalErr != nil {
		return "", errors.Wrap(ctx, unmarshalErr, "vault-cli returned no readable task for '"+task+"'")
	}
	path := strings.TrimSpace(payload.FilePath)
	if path == "" {
		return "", errors.New(ctx, "vault-cli resolved no file for task '"+task+"' — the park record has "+
			"nowhere to go, and a park with no record reads unverifiable for ever")
	}
	return path, nil
}

// replaceOrInsert puts the record line where the round's reader finds it, without
// stacking copies.
//
// One park per task is the normal case, so an existing line for this key is
// REPLACED: a re-park moves the instant, and stacking a second line leaves the
// page naming a re-check that has already passed.
func replaceOrInsert(text string, key string, line string) string {
	return replaceOrInsertKeys(text, []string{key}, line)
}

// replaceOrInsertKeys replaces an existing record line for any of the keys — the
// new event text and the previous one — so a re-park that rewrites the event
// text does not leave the previous `later (on …)` line behind beside the new
// one. When a page carries lines for several of the keys, the first is replaced
// and the others are dropped, leaving exactly one record line.
func replaceOrInsertKeys(text string, keys []string, line string) string {
	patterns := make([]*regexp.Regexp, 0, len(keys))
	for _, key := range keys {
		if key == "" {
			continue
		}
		patterns = append(patterns, regexp.MustCompile(
			`^[ \t]*(?:[-*][ \t]+)?later \(on `+regexp.QuoteMeta(key)+`\):.*$`))
	}
	if len(patterns) > 0 {
		rows := strings.Split(text, "\n")
		kept := make([]string, 0, len(rows))
		replaced := false
		for _, row := range rows {
			matched := false
			for _, pattern := range patterns {
				if pattern.MatchString(row) {
					matched = true
					break
				}
			}
			if !matched {
				kept = append(kept, row)
				continue
			}
			if !replaced {
				kept = append(kept, line)
				replaced = true
			}
		}
		if replaced {
			return strings.Join(kept, "\n")
		}
	}

	lines := strings.Split(text, "\n")
	start, level := -1, 0
	for index, row := range lines {
		match := progressHeadingPattern.FindStringSubmatch(strings.TrimSpace(row))
		if match != nil {
			start, level = index, len(match[1])
			break
		}
	}
	if start < 0 {
		// No section yet: create one, rather than appending a bare line to
		// whatever the page happens to end with.
		return strings.TrimRight(text, "\n") + "\n\n# Progress\n\n" + line + "\n"
	}
	end := len(lines)
	for index := start + 1; index < len(lines); index++ {
		if found := headingLevel(lines[index]); found >= 1 && found <= level {
			end = index
			break
		}
	}
	at := end
	// Stay inside the section: a blank separator before the next heading is the
	// page's own layout, not a slot for a new entry.
	for at > start+1 && strings.TrimSpace(lines[at-1]) == "" {
		at--
	}
	lines = append(lines[:at], append([]string{line}, lines[at:]...)...)
	return strings.Join(lines, "\n") + "\n"
}

func headingLevel(row string) int {
	match := headingLevelPattern.FindStringSubmatch(row)
	if match == nil {
		return 0
	}
	return len(match[1])
}

// writeParkRecord writes the `later (on …)` line the fleet round reads as the
// park's record. `previousKey` is the record's prior event text, when there was
// one, so a re-park that rewrites the event text replaces that line instead of
// stacking a second one beside it.
func writeParkRecord(
	ctx context.Context,
	cli VaultCLI,
	task string,
	key string,
	previousKey string,
	action string,
	vault string,
) error {
	path, err := taskFilePath(ctx, cli, task, vault)
	if err != nil {
		return err
	}
	payload, readErr := os.ReadFile(path)
	if readErr != nil {
		return errors.Wrap(ctx, readErr, "read the task page "+path)
	}
	text := string(payload)
	updated := replaceOrInsertKeys(text, []string{key, previousKey}, RecordLine(key, action))
	if updated != text {
		if writeErr := writeAtomicFile(path, []byte(updated)); writeErr != nil {
			return errors.Wrap(ctx, writeErr, "write the task page "+path)
		}
	}
	return nil
}

// writeTaskKey records the event key, the re-check instant and the park's own
// record.
//
// `defer_date` carries the full instant, not a bare date: the readers honour the
// time of day, so this is the field that actually resurfaces the row at the right
// moment. The event key rides alongside so a restarted round re-derives the watch
// from disk instead of arming a second one. `previousKey` is the record's prior
// event text, when there was one, so the prior `later (on …)` line is replaced
// rather than stacked.
func writeTaskKey(
	ctx context.Context,
	cli VaultCLI,
	task string,
	record *Watch,
	key string,
	previousKey string,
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
	return writeParkRecord(ctx, cli, task, key, previousKey, action, vault)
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
	previousKey string,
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
			if err := writeParkRecord(ctx, cli, task, key, previousKey, effective, vault); err != nil {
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
	return writeParkRecord(ctx, deps.VaultCLI, task, record.Event, "", DefaultAction(record.RecheckAt), vault)
}

func writeAtomicFile(path string, payload []byte) error {
	dir := filepath.Dir(path)
	handle, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmp := handle.Name()
	if _, writeErr := handle.Write(payload); writeErr != nil {
		_ = handle.Close()
		_ = os.Remove(tmp)
		return writeErr
	}
	if closeErr := handle.Close(); closeErr != nil {
		_ = os.Remove(tmp)
		return closeErr
	}
	if renameErr := os.Rename(tmp, path); renameErr != nil {
		_ = os.Remove(tmp)
		return renameErr
	}
	return nil
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}
