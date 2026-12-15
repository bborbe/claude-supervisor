// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// This file builds the task→topic map `ResolveOwner` reads for a worker, the
// filesystem equivalent of `owner.py`'s `declaring_topic()`.
//
// ⚠️ **A topic page that cannot be read is an ERROR, never "no topic".** An
// absent topics folder is a known absence and returns an empty map; a folder or
// page that exists and failed to read must not be folded into "this task has no
// topic", because that demotes the row to the fleet and resumes a worker whose
// live topic manager was merely unreadable. The caller passes an unanswerable
// `SubjectLive` when this errors, which keeps every subject as its owner.

// workerTopicOfDirs is `owner.py`'s `SUBJECT_DIRS["topic"]`: the current folder
// name first, then the lowercase spelling some vaults use.
var workerTopicOfDirs = []string{"23 Topics", "topics"}

// WorkerTopicOf scans a vault's topic pages and returns subject name → declaring
// topic for every goal a `## Goals` list declares.
//
// ⚠️ **Keys are casefolded, and the FIRST declaring topic wins.** `owner.py`'s
// `declares()` compares casefolded and its `declaring_topic()` walks the sorted
// entries, returning the first topic that declares the subject. Keying both the
// exact target and its lowercase spelling let a later topic's differently-cased
// declaration overwrite the exact-cased key of an earlier one, so an exact lookup
// returned the later topic instead of the first declaring one. Every lookup goes
// through `topicOfLookup`, which casefolds.
func WorkerTopicOf(ctx context.Context, vaultPath string) (map[string]string, error) {
	out := make(map[string]string)
	for _, dir := range workerTopicOfDirs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		directory := filepath.Join(vaultPath, dir)
		entries, err := os.ReadDir(directory)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, errors.Wrapf(ctx, err, "read topics dir %s failed", directory)
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !strings.HasSuffix(entry.Name(), ".md") {
				continue
			}
			// ⚠️ A `*.md` entry that is a directory is NOT skipped: `owner.py` opens
			// it and lets the OSError become `Unreadable` → `cannot-tell`. Skipping it
			// is fail-open — an unreadable topic page would produce a clean empty map
			// and the decider could resume a worker whose live topic manager exists.
			raw, readErr := os.ReadFile(filepath.Join(directory, entry.Name()))
			if readErr != nil {
				return nil, errors.Wrapf(ctx, readErr, "read topic page %s failed", entry.Name())
			}
			if !utf8.Valid(raw) {
				return nil, errors.Errorf(
					ctx, "read topic page %s failed: not valid UTF-8", entry.Name(),
				)
			}
			topic := strings.TrimSuffix(entry.Name(), ".md")
			for _, subject := range declaredSubjects(string(raw)) {
				rememberTopic(out, strings.ToLower(subject), topic)
			}
		}
	}
	return out, nil
}

// topicOfLookup resolves a subject in the topic map, exactly then casefolded.
//
// `declares()` compares casefolded, so `[[my goal]]` declares `My Goal`; the
// worker topic map keys casefolded, and this is the read point that makes the
// comparison case-insensitive for any casing. The exact key is checked first so
// an exact-keyed map (the flagged-rows index) keeps resolving.
func topicOfLookup(topicOf map[string]string, subject string) (string, bool) {
	if topic, ok := topicOf[subject]; ok {
		return topic, true
	}
	topic, ok := topicOf[strings.ToLower(subject)]
	return topic, ok
}

// rememberTopic records the first topic that declares a subject.
func rememberTopic(out map[string]string, subject, topic string) {
	if subject == "" {
		return
	}
	if _, seen := out[subject]; !seen {
		out[subject] = topic
	}
}

// declaredSubjects returns the goals a page's `## Goals` list declares.
//
// ⚠️ **Only a `-`/`*` bullet's FIRST wikilink declares.** A `## Goals` section
// routinely carries prose recording a goal's REMOVAL, and a section-wide scan
// reads that retraction as a declaration — which makes a goal look covered and
// suppresses its real card. This mirrors `owner.py`'s `declares()` exactly.
func declaredSubjects(text string) []string {
	var out []string
	for _, line := range goalsSectionLines(text) {
		trimmed := strings.TrimLeft(line, " \t")
		if !strings.HasPrefix(trimmed, "- ") && !strings.HasPrefix(trimmed, "* ") {
			continue
		}
		start := strings.Index(trimmed, "[[")
		if start == -1 {
			continue
		}
		rest := trimmed[start+2:]
		end := strings.IndexAny(rest, "]]|#")
		if end == -1 {
			continue
		}
		target := strings.TrimSpace(rest[:end])
		if target == "" {
			continue
		}
		out = append(out, sweepgate.UnescapeApostrophes(target))
	}
	return out
}

// goalsSectionLines returns the lines under `## Goals` up to the next level-1 or
// level-2 heading.
//
// ⚠️ **A `###` subsection stays inside `## Goals`** — a topic page groups its
// goals under `### Lever …` headings — while any `#`/`##` heading ends it. Ending
// on every heading would miss the grouped goals; continuing past `# Progress`
// would read a progress entry as a declaration.
func goalsSectionLines(text string) []string {
	var out []string
	inside := false
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			level := len(trimmed) - len(strings.TrimLeft(trimmed, "#"))
			if level <= 2 {
				inside = strings.EqualFold(trimmed, "## goals")
			}
			continue
		}
		if inside {
			out = append(out, line)
		}
	}
	return out
}
