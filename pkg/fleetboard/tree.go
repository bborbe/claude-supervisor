// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"sort"
	"strings"
)

// Role is the grouping's verdict on what a session is.
type Role string

const (
	// RoleManager is a session that manages a subject page.
	RoleManager Role = "manager"
	// RoleWorker is a session that does work under a manager.
	RoleWorker Role = "worker"
	// RoleUnmanaged is a session no manager covers.
	RoleUnmanaged Role = "unmanaged"
)

// ParentUnmanaged is the Row.Parent value for a session no manager covers. It is
// distinct from "" (a top-level row) and from a session id.
const ParentUnmanaged = "unmanaged"

// UnmanagedLabel names the second root-level group.
const UnmanagedLabel = "Unmanaged"

// Tree glyphs. The root is flush left, its children branch from it, and a
// grandchild carries its parent's continuation bar.
const (
	TreeBranch = "├ "
	TreeLast   = "└ "
	TreePipe   = "│   "
	TreeBlank  = "    "
)

// Row is one registry entry, classified and labelled. Every field is passed in,
// so the bucket fixtures exercise the tree without a live fleet.
type Row struct {
	SessionID string
	Bucket    Bucket
	Label     string
	Role      Role
	// TaskTitle is the task this row resolved to, or "".
	TaskTitle string
	// TaskTitleReason explains a missing or surprising TaskTitle.
	TaskTitleReason string
	// Subject is the managed page's title, or "".
	Subject string
	// Parent is a session id, ParentUnmanaged, or "" for a top-level row.
	Parent string
	// Age is the raw transcript age in seconds. nil means unreadable, which is
	// kept distinct from an infinite age ("nothing was ever written").
	Age *float64
	// Unblocks is what would move this session forward.
	Unblocks string
	// Cells is the five-column render, before the tree glyph is written into [0].
	Cells []string
}

// Subject is a manager's scope: its kind (`root`, `goal` or `topic`) and title.
type Subject struct {
	Kind  string
	Title string
}

// Grouping is who each session answers to, and in what role. Pure data — tests
// build one. A nil *Grouping degrades flat: every session is a top-level worker,
// which is what a caller with no vault to read gets.
type Grouping struct {
	Root     string
	Roles    map[string]Role
	Parents  map[string]string
	Subjects map[string]Subject
}

// RoleOf returns the session's role, defaulting to RoleWorker.
func (g *Grouping) RoleOf(sid string) Role {
	if g == nil {
		return RoleWorker
	}
	if r, ok := g.Roles[sid]; ok {
		return r
	}
	return RoleWorker
}

// ParentOf returns the session's parent ("" for top-level, ParentUnmanaged, or a
// session id).
func (g *Grouping) ParentOf(sid string) string {
	if g == nil {
		return ""
	}
	return g.Parents[sid]
}

// SubjectOf returns the session's scope, when it manages one.
func (g *Grouping) SubjectOf(sid string) (Subject, bool) {
	if g == nil {
		return Subject{}, false
	}
	s, ok := g.Subjects[sid]
	return s, ok
}

// SubjectTitleOf returns only the managed page's title, or "".
func (g *Grouping) SubjectTitleOf(sid string) string {
	s, ok := g.SubjectOf(sid)
	if !ok {
		return ""
	}
	return s.Title
}

// ageKey orders a sibling group longest-inactive first.
//
// It reads the row's raw seconds, never the rendered cell: the column is nine
// characters wide, so "20h ago" and "3h59m ago" do not sort the way their
// durations do. An infinite age (no transcript) is the most stale reading there
// is, so it leads; a nil age sorts last and stays distinct from infinite.
func ageKey(r Row) (float64, float64) {
	if r.Age == nil {
		return 1, 0
	}
	return 0, -*r.Age
}

func ageLess(a, b Row) bool {
	a0, a1 := ageKey(a)
	b0, b1 := ageKey(b)
	if a0 != b0 {
		return a0 < b0
	}
	return a1 < b1
}

func kidLess(a, b Row) bool {
	am, bm := a.Role == RoleManager, b.Role == RoleManager
	if am != bm {
		return am
	}
	if ageLess(a, b) {
		return true
	}
	if ageLess(b, a) {
		return false
	}
	return strings.ToLower(a.Label) < strings.ToLower(b.Label)
}

func subjectSuffix(g *Grouping, sid string) string {
	s, ok := g.SubjectOf(sid)
	if !ok {
		return ""
	}
	if s.Kind == "topic" || s.Kind == "goal" {
		return " (" + s.Kind + ")"
	}
	return ""
}

func glyph(last bool) string {
	if last {
		return TreeLast
	}
	return TreeBranch
}

func childPrefix(prefix string, last, top bool) string {
	if top {
		return ""
	}
	if last {
		return prefix + TreeBlank
	}
	return prefix + TreePipe
}

// BuildTree returns the drawable rows: group headers plus one row per session, in
// tree order. It also returns the drawn session ids in emission order (what the
// coverage assertion counts) and a slice parallel to the render rows giving each
// row's session id (nil for a group header), so a renderer can link the Session
// cell without parsing the glyphs back into ids.
//
// With no live root every top-level row draws flush: the tree loses its single
// spine but stays complete. That is the honest degradation — inventing a root row
// would put a session in the table that does not exist.
func BuildTree(rows []Row, g *Grouping) (renderRows [][]string, ordered []string, sids []*string) {
	d := &treeDrawer{byParent: groupByParent(rows), g: g}
	d.drawRoots(rows, g)
	d.drawUnmanaged()
	return d.render, d.ordered, d.sids
}

type treeDrawer struct {
	byParent map[string][]Row
	g        *Grouping
	render   [][]string
	ordered  []string
	sids     []*string
}

func groupByParent(rows []Row) map[string][]Row {
	byParent := map[string][]Row{}
	for _, r := range rows {
		byParent[r.Parent] = append(byParent[r.Parent], r)
	}
	for k, kids := range byParent {
		sort.SliceStable(kids, func(i, j int) bool { return kidLess(kids[i], kids[j]) })
		byParent[k] = kids
	}
	return byParent
}

func findRoot(rows []Row, g *Grouping) *Row {
	if g == nil || g.Root == "" {
		return nil
	}
	for i := range rows {
		if rows[i].SessionID == g.Root {
			return &rows[i]
		}
	}
	return nil
}

func (d *treeDrawer) drawRoots(rows []Row, g *Grouping) {
	if root := findRoot(rows, g); root != nil {
		d.draw(*root, "", true, true)
		return
	}
	tops := d.byParent[""]
	for i, r := range tops {
		d.draw(r, "", i == len(tops)-1, true)
	}
}

func (d *treeDrawer) drawUnmanaged() {
	unmanaged := d.byParent[ParentUnmanaged]
	if len(unmanaged) == 0 {
		return
	}
	d.render = append(d.render, []string{UnmanagedLabel, "", "", "", ""})
	d.sids = append(d.sids, nil) // a group header, not a session — nothing to link
	for i, r := range unmanaged {
		d.draw(r, "", i == len(unmanaged)-1, false)
	}
}

func (d *treeDrawer) draw(row Row, prefix string, last, top bool) {
	cells := append([]string(nil), row.Cells...)
	if top {
		cells[0] = row.Label
	} else {
		cells[0] = prefix + glyph(last) + row.Label + subjectSuffix(d.g, row.SessionID)
	}
	d.render = append(d.render, cells)
	d.ordered = append(d.ordered, row.SessionID)
	sid := row.SessionID
	d.sids = append(d.sids, &sid)

	kids := d.byParent[row.SessionID]
	for i, kid := range kids {
		d.draw(kid, childPrefix(prefix, last, top), i == len(kids)-1, false)
	}
}
