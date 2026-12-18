// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package fleetlegs writes the acting leg's counts into a round's digest — one home for
// their shape.
//
// The problem it ends: the keep-alive leg restarted a manager and printed a count, and that
// count reached the round's tool output and nothing else. The artifact that survives the
// round said nothing about it — measured 2026-11-06, a real 69-line digest over 24 sessions
// returned `grep -c 'unactioned:'` = **0**.
//
// Three properties are load-bearing:
//
//   - **A suppressed leg and a leg that ran and found nothing must never print the same
//     thing.** Hence `not run — <reason>`, and hence `--check` treating the sweep's own seed
//     reason as NOT RECORDED: the shape exists, but no leg has spoken for that key.
//   - **A bare `dead-workers` number is refused.** The scan cannot finish inside its own
//     timeout, so the author must say `--floor` or `--exact`; a bare number reads as a
//     measurement.
//   - **A write preserves the digest's mode AND mtime.** The attention-controller
//     `fleet-digest-notify` tick ages a round by that mtime, so a leg write that bumped it
//     would make a lapsed round read fresh to the
//     staleness watcher — a leg must not be able to silence the check that reports a dead
//     loop.
//
// Exit codes: 0 ok, 1 the digest is missing a line (`--check`) or is INCOMPLETE (`--status`),
// 2 the digest could not be read or written.
package fleetlegs

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// osErrorMessage renders an I/O error the way Python's OSError does —
// `[Errno 21] Is a directory: '/path'` — because the verdict text is a contract the
// parity fixture pins and callers grep. Go's own `open /path: is a directory` is a
// different string, and the strerror table is lower-case where Python's is capitalised.
func osErrorMessage(err error) string {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		var errno syscall.Errno
		if errors.As(pathErr.Err, &errno) {
			text := errno.Error()
			if text != "" {
				text = strings.ToUpper(text[:1]) + text[1:]
			}
			return fmt.Sprintf("[Errno %d] %s: '%s'", int(errno), text, pathErr.Path)
		}
	}
	return err.Error()
}

// Keys is the render order — a slice, not a set: the digest's line order is part of its shape.
var Keys = []string{"lapsed-managers", "topicless-goal-managers", "dead-workers"}

// LegOf maps each key to its leg.
var LegOf = map[string]string{
	"lapsed-managers":        "keep-alive",
	"topicless-goal-managers": "keep-alive",
	"dead-workers":           "keep-alive",
}

// KeysOf maps a leg to its keys.
var KeysOf = map[string][]string{
	"keep-alive": {"lapsed-managers", "topicless-goal-managers", "dead-workers"},
}

// FloorKey is the only key a floor marker may describe.
const FloorKey = "dead-workers"

// FloorSuffix labels a count as a lower bound.
const FloorSuffix = " (lower bound, scan incomplete)"

// Section is the digest's section header.
const Section = "LEGS"

// NotRun is the prefix a suppressed leg's line carries.
const NotRun = "not run — "

// SeedReason is the sweep reader's seed. `--check` treats it as NOT RECORDED: the shape
// exists, but no leg has spoken for that key.
const SeedReason = "no reading recorded this round"

const (
	// ExitIncomplete is a digest missing a line, or a status of INCOMPLETE.
	ExitIncomplete = 1
	// ExitFailed is a digest that could not be read or written.
	ExitFailed = 2
)

var countPattern = regexp.MustCompile(
	`^(?P<leg>[\w-]+): unactioned: (?P<n>\d+) (?P<key>[\w-]+)(?P<floor> \(lower bound, scan incomplete\))?$`)

var notRunPattern = regexp.MustCompile(`^(?P<leg>[\w-]+): not run — (?P<reason>.+?)(?: · (?P<keys>.+))?$`)

// Entry is one parsed LEGS line.
type Entry struct {
	Leg     string
	Kind    string // "count" or "notrun"
	Count   int
	Floor   bool
	Reason  string
	Keys    []string
}

// Resolve returns the leg and its keys for a key or a leg name, or ok=false.
func Resolve(target string) (string, []string, bool) {
	if leg, isKey := LegOf[target]; isKey {
		return leg, []string{target}, true
	}
	if keys, isLeg := KeysOf[target]; isLeg {
		return target, append([]string{}, keys...), true
	}
	return "", nil, false
}

// SplitLines mirrors Python's `str.splitlines()`: a trailing newline does not produce a
// final empty element, which is what makes the round-trip byte-exact.
func SplitLines(text string) []string {
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// SplitSection returns (before, body, after) around the `LEGS` header. body is nil when the
// section is absent — the pre-fix shape, which `--check` fails on.
func SplitSection(lines []string) ([]string, []string, []string) {
	for index, line := range lines {
		if strings.TrimSpace(line) == Section {
			end := index + 1
			for end < len(lines) && (strings.HasPrefix(lines[end], " ") || strings.HasPrefix(lines[end], "\t")) {
				end++
			}
			return lines[:index+1], lines[index+1 : end], lines[end:]
		}
	}
	return append([]string{}, lines...), nil, nil
}

// Parse reads the section body. An unparseable line is an error, never silently dropped.
func Parse(body []string) ([]Entry, []string) {
	entries := []Entry{}
	errors := []string{}
	for _, line := range body {
		text := strings.TrimSpace(line)
		if text == "" {
			continue
		}
		if match := countPattern.FindStringSubmatch(text); match != nil {
			count, _ := strconv.Atoi(match[2])
			entries = append(entries, Entry{
				Leg: match[1], Kind: "count", Count: count,
				Floor: match[4] != "", Keys: []string{match[3]},
			})
			continue
		}
		if match := notRunPattern.FindStringSubmatch(text); match != nil {
			// A not-run line may omit its key list when it covers the WHOLE leg — the sweep
			// seeds it that way, and the leg name then implies the keys.
			keys := []string{}
			for _, key := range strings.Split(match[3], ",") {
				if trimmed := strings.TrimSpace(key); trimmed != "" {
					keys = append(keys, trimmed)
				}
			}
			if len(keys) == 0 {
				keys = append([]string{}, KeysOf[match[1]]...)
			}
			entries = append(entries, Entry{Leg: match[1], Kind: "notrun", Reason: match[2], Keys: keys})
			continue
		}
		errors = append(errors, text)
	}
	return entries, errors
}

// orderKey is the render position of an entry's first known key.
func orderKey(entry Entry) int {
	best := len(Keys)
	for _, key := range entry.Keys {
		for index, known := range Keys {
			if key == known && index < best {
				best = index
			}
		}
	}
	return best
}

// Render sorts and formats the entries.
func Render(entries []Entry) []string {
	sorted := append([]Entry{}, entries...)
	sort.SliceStable(sorted, func(i, j int) bool { return orderKey(sorted[i]) < orderKey(sorted[j]) })
	out := make([]string, 0, len(sorted))
	for _, entry := range sorted {
		if entry.Kind == "count" {
			suffix := ""
			if entry.Floor {
				suffix = FloorSuffix
			}
			out = append(out, fmt.Sprintf("  %s: unactioned: %d %s%s", entry.Leg, entry.Count, entry.Keys[0], suffix))
			continue
		}
		// Print the key list only when it is a STRICT SUBSET of the leg's keys: a line
		// covering the whole leg is unambiguous from the leg name alone.
		partial := !sameKeys(entry.Keys, KeysOf[entry.Leg])
		suffix := ""
		if partial {
			suffix = " · " + strings.Join(entry.Keys, ", ")
		}
		out = append(out, fmt.Sprintf("  %s: %s%s%s", entry.Leg, NotRun, entry.Reason, suffix))
	}
	return out
}

// sameKeys reports set equality, order-insensitively.
func sameKeys(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	a := append([]string{}, left...)
	b := append([]string{}, right...)
	sort.Strings(a)
	sort.Strings(b)
	for index := range a {
		if a[index] != b[index] {
			return false
		}
	}
	return true
}

// SetCount replaces one key's reading with a count line, dropping it from any not-run line.
func SetCount(entries []Entry, key string, count int, floor bool) []Entry {
	out := make([]Entry, 0, len(entries)+1)
	for _, entry := range entries {
		keys := []string{}
		for _, existing := range entry.Keys {
			if existing != key {
				keys = append(keys, existing)
			}
		}
		if len(keys) == 0 {
			continue
		}
		entry.Keys = keys
		out = append(out, entry)
	}
	out = append(out, Entry{Leg: LegOf[key], Kind: "count", Count: count, Floor: floor, Keys: []string{key}})
	return out
}

// SetNotRun collapses the leg's named keys into one not-run line.
func SetNotRun(entries []Entry, leg string, keys []string, reason string) []Entry {
	named := map[string]bool{}
	for _, key := range keys {
		named[key] = true
	}
	out := make([]Entry, 0, len(entries)+1)
	for _, entry := range entries {
		remaining := []string{}
		for _, existing := range entry.Keys {
			if !named[existing] {
				remaining = append(remaining, existing)
			}
		}
		if len(remaining) == 0 {
			continue
		}
		entry.Keys = remaining
		out = append(out, entry)
	}
	out = append(out, Entry{Leg: leg, Kind: "notrun", Reason: reason, Keys: append([]string{}, keys...)})
	return out
}

// Check returns the problems with a digest's LEGS section. Empty means every key carries a
// RECORDED reading.
func Check(entries []Entry, errors []string) []string {
	problems := []string{}
	for _, line := range errors {
		problems = append(problems, fmt.Sprintf("unparseable LEGS line: '%s'", line))
	}
	seen := map[string][]Entry{}
	for _, entry := range entries {
		for _, key := range entry.Keys {
			if _, known := LegOf[key]; !known {
				problems = append(problems, fmt.Sprintf("unknown key '%s' in a LEGS line", key))
				continue
			}
			seen[key] = append(seen[key], entry)
			if LegOf[key] != entry.Leg {
				problems = append(problems, fmt.Sprintf("key '%s' is rendered under leg '%s' but belongs to '%s'",
					key, entry.Leg, LegOf[key]))
			}
		}
	}
	for _, key := range Keys {
		readings := seen[key]
		switch {
		case len(readings) == 0:
			problems = append(problems, fmt.Sprintf("no line for '%s'", key))
		case len(readings) > 1:
			problems = append(problems, fmt.Sprintf("'%s' is covered %d times", key, len(readings)))
		case readings[0].Kind == "notrun" && readings[0].Reason == SeedReason:
			problems = append(problems, fmt.Sprintf(
				"no reading recorded for '%s' — the sweep's seed is still standing, so the leg "+
					"neither counted nor said why", key))
		}
	}
	return problems
}

// StatusLine is the round's ONE-LINE verdict: a string the render copies rather than a
// sentence a model paraphrases — a verdict that can be softened is how a failed round reads
// as a clean one.
func StatusLine(digest string) (string, int) {
	body, err := os.ReadFile(digest)
	if err != nil {
		return fmt.Sprintf("legs: UNKNOWN — cannot read %s: %s", digest, osErrorMessage(err)), ExitFailed
	}
	_, section, _ := SplitSection(strings.Split(string(body), "\n"))
	if section == nil {
		return fmt.Sprintf("legs: INCOMPLETE — the digest carries no %s section, so no leg spoke", Section),
			ExitIncomplete
	}
	entries, errors := Parse(section)
	if problems := Check(entries, errors); len(problems) > 0 {
		return "legs: INCOMPLETE — " + problems[0], ExitIncomplete
	}
	return "legs: OK — every acting leg recorded a reading", 0
}

// WriteAtomic replaces the digest, preserving the mode and mtime of the file it replaces.
//
// ⚠️ **The mtime is not cosmetic.** The attention-controller `fleet-digest-notify` tick
// ages a round by this file's mtime whenever its `snapshot written:` line names no
// parseable baseline, so a leg rewrite that
// bumped the mtime would make a lapsed round read fresh to the staleness watcher.
func WriteAtomic(path string, lines []string, keep os.FileInfo) error {
	directory := filepath.Dir(path)
	handle, err := os.CreateTemp(directory, ".fleet-legs-*.tmp")
	if err != nil {
		return err
	}
	temporary := handle.Name()
	defer func() {
		if _, statErr := os.Stat(temporary); statErr == nil {
			_ = os.Remove(temporary)
		}
	}()
	if _, err := handle.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		_ = handle.Close()
		return err
	}
	if err := handle.Close(); err != nil {
		return err
	}
	// Mode and mtime are set on the TEMP file, before the replace: doing it after would mean
	// a failed chmod reports failure for a write that already landed.
	if keep != nil {
		if err := os.Chmod(temporary, keep.Mode().Perm()); err != nil {
			return err
		}
		if err := os.Chtimes(temporary, keep.ModTime(), keep.ModTime()); err != nil {
			return err
		}
	}
	return os.Rename(temporary, path)
}

// WriteDigest splices the new body into the digest and persists it.
//
// One home for the splice: a digest that carries no LEGS section is the pre-fix shape, and
// the header must go in WITH its body, in the template position — immediately before NOTES —
// rather than the header there and the body at EOF.
func WriteDigest(digest string, before, body, after, newBody []string, errOut io.Writer) int {
	var lines []string
	if body == nil {
		cut := len(before)
		for index, line := range before {
			if strings.HasPrefix(strings.TrimSpace(line), "NOTES") {
				cut = index
				break
			}
		}
		lines = append(append(append([]string{}, before[:cut]...), Section), newBody...)
		lines = append(lines, before[cut:]...)
	} else {
		lines = append(append(append([]string{}, before...), newBody...), after...)
	}
	info, statErr := os.Stat(digest)
	if statErr != nil {
		fmt.Fprintf(errOut, "fleet-legs: cannot write %s: %v\n", digest, statErr)
		return ExitFailed
	}
	if err := WriteAtomic(digest, lines, info); err != nil {
		fmt.Fprintf(errOut, "fleet-legs: cannot write %s: %v\n", digest, err)
		return ExitFailed
	}
	return 0
}

// now is the package's only clock use, kept for the doc comment's sake in tests.
var _ = time.Now
