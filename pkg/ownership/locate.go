// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ownership

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// SubjectDirs names the vault folders that hold subject pages. Both generations are listed so a
// vault left on the older layer names still resolves. "fleet" is deliberately absent: the fleet
// manager manages no page, and falling back to the goal folders for that branch would resolve a
// GOAL page as if it were the fleet's subject.
var SubjectDirs = map[string][]string{
	"goal":  {"24 Goals", "23 Goals", "goals"},
	"topic": {"23 Topics", "topics"},
	"task":  {"25 Tasks", "24 Tasks", "tasks"},
}

// Locate returns the subject page's path and an empty reason, or "" and the reason it could not
// be shown that there is none.
//
// An unreadable FOLDER is not an absent page, and the two must not collapse: the caller answers
// not-owner when no page exists, and not-owner licenses a second keeper. A directory this process
// cannot list tells us nothing about whether the subject has a manager, so it is reported as a
// reason and the caller answers cannot-tell. A folder that genuinely is not there IS a known
// absence — the vault may keep its goals elsewhere — so it stays on the not-owner path.
func Locate(vault string, subject string, branch string, directory string) (string, string) {
	dirs, known := SubjectDirs[branch]
	if !known {
		return "", ""
	}
	roots := dirs
	if directory != "" {
		roots = []string{directory}
	}
	wanted := strings.ToLower(subject) + ".md"
	for _, root := range roots {
		// An absolute `directory` override is used as-is: filepath.Join would nest it under the
		// vault, whereas os.path.join (the Python this ports) returns the absolute path, so the
		// two would disagree about which directory a page is looked up in.
		base := root
		if !filepath.IsAbs(root) {
			base = filepath.Join(vault, root)
		}
		entries, err := os.ReadDir(base)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return "", fmt.Sprintf("%s is unreadable (%v)", base, err)
		}
		for _, entry := range entries {
			if strings.ToLower(entry.Name()) == wanted {
				return filepath.Join(base, entry.Name()), ""
			}
		}
	}
	return "", ""
}

// PagePath returns the subject page's path, matched by exact basename — never a fuzzy or prefix
// match, because two subjects may differ only in punctuation and a prefix match would read one
// goal's manager as another's.
//
// A caller that decides an OWNERSHIP verdict must use Locate instead: this returns "" for both
// "no such page" and "the folder could not be read", and only the first of those is a known
// absence.
func PagePath(vault string, subject string, branch string, directory string) string {
	path, _ := Locate(vault, subject, branch, directory)
	return path
}
