// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"strings"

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

// workerTopicOfDir is the directory a topic map is built from.
const workerTopicOfDir = "23 Topics"

// WorkerTopicOf scans a vault's topic pages and returns subject name → declaring
// topic, for every wikilink a `## Goals` section carries.
//
// A goal and a task are both rungs `ResolveOwner` may walk, so both are keyed the
// same way: the wikilink target is the subject, the page it appears on is the
// topic. The first topic to declare a subject wins, which keeps the mapping
// stable across ticks.
func WorkerTopicOf(ctx context.Context, vaultPath string) (map[string]string, error) {
	out := make(map[string]string)
	directory := filepath.Join(vaultPath, workerTopicOfDir)
	entries, err := os.ReadDir(directory)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, errors.Wrapf(ctx, err, "read topics dir %s failed", directory)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(directory, entry.Name()))
		if readErr != nil {
			return nil, errors.Wrapf(ctx, readErr, "read topic page %s failed", entry.Name())
		}
		topic := strings.TrimSuffix(entry.Name(), ".md")
		for _, subject := range goalsSectionSubjects(string(raw)) {
			if _, seen := out[subject]; !seen {
				out[subject] = topic
			}
		}
	}
	return out, nil
}

// goalsSectionSubjects returns every wikilink target inside the page's `## Goals`
// section, YAML-unescaped the way the rest of the owner ladder unwraps one.
func goalsSectionSubjects(text string) []string {
	var out []string
	inside := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "## ") {
			inside = strings.EqualFold(strings.TrimSpace(line), "## goals")
			continue
		}
		if !inside {
			continue
		}
		for _, match := range wikilinkNameRe.FindAllStringSubmatch(line, -1) {
			name := strings.TrimSpace(match[1])
			if name == "" {
				continue
			}
			out = append(out, sweepgate.UnescapeApostrophes(name))
		}
	}
	return out
}
