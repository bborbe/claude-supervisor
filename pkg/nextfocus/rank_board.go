// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package nextfocus

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
)

// boardKindOrder is the resolution order a page name is looked up in: task, goal,
// objective, topic — the order the four board directories used.
var boardKindOrder = []string{"task", "goal", "objective", "topic"}

// rowEntry is one resolved board row: its kind and the vault-api row.
type rowEntry struct {
	kind string
	row  pkg.VaultAPIRow
}

// rowSource is the vault-api row set next-focus ranks over, built once per Build
// from the VaultAPIClient: every task, goal, objective and topic row.
type rowSource struct {
	byKind map[string][]pkg.VaultAPIRow
	byName map[string]rowEntry
}

func newRowSource(ctx context.Context, client pkg.VaultAPIClient) (*rowSource, error) {
	src := &rowSource{
		byKind: map[string][]pkg.VaultAPIRow{},
		byName: map[string]rowEntry{},
	}
	for _, kind := range boardKindOrder {
		rows, err := client.ListAll(ctx, kind)
		if err != nil {
			return nil, err
		}
		src.byKind[kind] = rows
		for _, row := range rows {
			key := strings.ToLower(row.Title)
			if _, ok := src.byName[key]; !ok {
				src.byName[key] = rowEntry{kind: kind, row: row}
			}
		}
	}
	return src, nil
}

func (s *rowSource) lookup(name string) (rowEntry, bool) {
	if s == nil {
		return rowEntry{}, false
	}
	entry, ok := s.byName[strings.ToLower(name)]
	return entry, ok
}

func (s *rowSource) ofKind(kind string) []pkg.VaultAPIRow {
	if s == nil {
		return nil
	}
	return s.byKind[kind]
}

// boardPage is one cached board read: the kind it resolved to, the vault-relative
// path and the typed vault-api row. An unresolved name has kind "".
type boardPage struct {
	kind string
	path string
	row  pkg.VaultAPIRow
}

// RankBoard is the vault's task/goal/topic/objective rows, resolved by name and
// cached. It wraps the shared Board so both verbs resolve pages the same way.
type RankBoard struct {
	Board
	rows  *rowSource
	cache map[string]boardPage
}

func newRankBoard(vault, tasksDir string, rows *rowSource) *RankBoard {
	return &RankBoard{
		Board: Board{Vault: vault, TasksDir: tasksDir},
		rows:  rows,
		cache: map[string]boardPage{},
	}
}

// read resolves name to its typed row, caching the answer. A name that does not
// resolve reports an empty boardPage — never a partial one.
func (b *RankBoard) read(name string) boardPage {
	if page, ok := b.cache[name]; ok {
		return page
	}
	page := boardPage{}
	if entry, ok := b.rows.lookup(name); ok {
		page = boardPage{
			kind: entry.kind,
			path: filepath.Join(b.Vault, entry.row.Path),
			row:  entry.row,
		}
	}
	b.cache[name] = page
	return page
}

// ResolvePage is the page a link names, carrying the filename's real casing — the
// row's Title is the directory entry's stem, which is the name proposed() keys on.
func (b *RankBoard) ResolvePage(name string) (string, string) {
	if !safeName(name) {
		return "", ""
	}
	entry, ok := b.rows.lookup(name)
	if !ok {
		return "", ""
	}
	return entry.kind, filepath.Join(b.Vault, entry.row.Path)
}
