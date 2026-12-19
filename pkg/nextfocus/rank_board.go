// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package nextfocus

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/text/cases"
)

// boardPage is one cached board read: the kind and path it resolved to, its
// frontmatter, and whether the operator flag admits it.
type boardPage struct {
	kind     string
	path     string
	fm       map[string]string
	approved bool
}

// RankBoard is the vault's task/goal/topic/objective pages, read lazily and cached.
// It wraps the shared Board so both verbs resolve pages the same way.
type RankBoard struct {
	Board
	cache map[string]boardPage
}

func newRankBoard(vault, tasksDir string) *RankBoard {
	return &RankBoard{
		Board: Board{Vault: vault, TasksDir: tasksDir},
		cache: map[string]boardPage{},
	}
}

// read resolves name and parses its frontmatter, caching the answer. A page that does
// not resolve, or whose file cannot be read, reports an empty frontmatter — never a
// partial one.
func (b *RankBoard) read(name string) boardPage {
	if page, ok := b.cache[name]; ok {
		return page
	}
	kind, path := b.Find(name)
	if path == "" {
		page := boardPage{}
		b.cache[name] = page
		return page
	}
	text, reason := ReadText(path)
	var fm map[string]string
	var approved bool
	if text != "" {
		fm, approved = ParseFrontmatter(text)
	}
	if reason != "" {
		fm, approved = nil, false
	}
	page := boardPage{kind: kind, path: path, fm: fm, approved: approved}
	b.cache[name] = page
	return page
}

// ResolvePage is the page a link names, carrying the filename's real casing.
//
// `Find()` builds the path from the LINK's own text, which is the wrong name to key an
// exclusion on: on a case-insensitive filesystem `[[deferred one]]` resolves to a stem
// spelled the link's way while `proposed()` keys on the directory entry's
// `Deferred One`, and on a case-sensitive one the same link resolves to nothing at
// all. Matching the entry by its casefolded stem returns the name `proposed()` will
// use, on either filesystem.
func (b *RankBoard) ResolvePage(name string) (string, string) {
	if !safeName(name) {
		return "", ""
	}
	target := cases.Fold().String(name)
	for _, dir := range b.dirs() {
		entries, err := os.ReadDir(dir.path)
		if err != nil {
			continue
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		sort.Strings(names)
		for _, entry := range names {
			if !strings.HasSuffix(entry, ".md") {
				continue
			}
			stem := strings.TrimSuffix(entry, ".md")
			if cases.Fold().String(stem) == target {
				return dir.kind, filepath.Join(dir.path, entry)
			}
		}
	}
	return "", ""
}

// readMarkdownDir lists a directory's `*.md` entries as full paths, sorted by name.
// A missing or unreadable directory yields no entries and no error — the Python's
// `glob("*.md")` yields nothing there too.
func readMarkdownDir(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".md") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	paths := make([]string, 0, len(names))
	for _, name := range names {
		paths = append(paths, filepath.Join(dir, name))
	}
	return paths
}
