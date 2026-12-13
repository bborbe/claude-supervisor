// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package rebaseagent

import (
	"path/filepath"
	"strings"
)

// The size defaults a repo set starts from.
const (
	MaxAdditionsDefault    = 2000
	MaxChangedFilesDefault = 40
)

// Repo is one entry of the repo set.
type Repo struct {
	Repo            string
	Path            string
	MaxAdditions    int
	MaxChangedFiles int
}

// ParseRepoSet reads the repo set from `text`.
//
// ⚠️ **A missing, empty or malformed set is an error, never an empty result.** An empty repo
// list renders the clean-queue line, which reads as "nothing is behind" when the truth is
// "nothing was examined".
//
// ⚠️ **Both halves must be non-empty, neither may be a traversal segment, and no whitespace may
// survive.** `bborbe/` would derive the workspaces directory itself as the clone path and
// `bborbe/..` its parent, so a set that merely *looks* valid would sweep a directory that is not
// a repo — and the clone loop reads the same file and derives its target the same way.
func ParseRepoSet(text, source string, home string) ([]Repo, error) {
	repos := make([]Repo, 0, 8)
	seen := make(map[string]struct{}, 8)
	for _, line := range strings.Split(text, "\n") {
		entry := strings.TrimSpace(strings.SplitN(line, "#", 2)[0])
		if entry == "" {
			continue
		}
		owner, name, found := strings.Cut(entry, "/")
		if !found ||
			strings.Contains(name, "/") ||
			owner == "" ||
			name == "" ||
			owner == "." || owner == ".." ||
			name == "." || name == ".." ||
			strings.ContainsAny(entry, " \t\r\f\v") {
			return nil, ErrRefusal(source + ": " + entry + " is not owner/name — the clone " +
				"loop reads the same file and derives its target directory from the name " +
				"after the slash")
		}
		if _, dup := seen[entry]; dup {
			return nil, ErrRefusal(source + ": " + entry + " is listed twice — a duplicate " +
				"sweeps the same repo twice and emits duplicate rows")
		}
		seen[entry] = struct{}{}
		repos = append(repos, Repo{
			Repo:            entry,
			Path:            filepath.Join(home, "Documents", "workspaces", name),
			MaxAdditions:    MaxAdditionsDefault,
			MaxChangedFiles: MaxChangedFilesDefault,
		})
	}
	if len(repos) == 0 {
		return nil, ErrRefusal("repo set in " + source + " is empty — refusing to report a clean queue")
	}
	return repos, nil
}
