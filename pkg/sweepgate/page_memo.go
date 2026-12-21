// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import "context"

// pageMemo is one pass's memo of the goal/topic page reads.
//
// A subject's own page is read twice per tick — once by ResolveSubject to
// resolve the subject, and again by RenderTable's goalRow/topicRow for its
// checkbox tallies — and a topic's member goals are read by the topic's render
// as well as by each armed goal's own tick. Measured 2026-12-21 on pid 20119
// (v0.573.0): RenderTable's goalRow was 61 MB of the 819 MB
// sweepgate.(*TickRunner).Run profile (7.5 %), and every call is two HTTP reads
// through SubjectPages.Page.
type pageMemo struct {
	source   SubjectSource
	pages    map[string]PageDocument
	misses   map[string]bool
	subjects map[string][]string
}

// newPageMemo wraps source in a pass memo. A nil source returns nil: nil means
// "page reads are disabled", and wrapping it would turn a disabled read into a
// panic on the first Page call.
func newPageMemo(source SubjectSource) *pageMemo {
	if source == nil {
		return nil
	}
	return &pageMemo{
		source:   source,
		pages:    map[string]PageDocument{},
		misses:   map[string]bool{},
		subjects: map[string][]string{},
	}
}

// ListSubjects memoizes the listing per (vaultPath, kind): ResolveSubject lists
// both kinds for every subject of the pass.
func (m *pageMemo) ListSubjects(
	ctx context.Context,
	vaultPath, kind string,
) ([]string, error) {
	key := vaultPath + "\x00" + kind
	if names, ok := m.subjects[key]; ok {
		return names, nil
	}
	names, err := m.source.ListSubjects(ctx, vaultPath, kind)
	if err != nil {
		return nil, err
	}
	m.subjects[key] = names
	return names, nil
}

// Page returns the memoized document for (vaultPath, relPath).
//
// A missing page is memoized too, so a goal whose page does not exist is not
// asked for again in the same pass. An ERROR is never memoized: a transient
// index failure must not turn every later read in the pass into a miss.
func (m *pageMemo) Page(
	ctx context.Context,
	vaultPath, relPath string,
) (PageDocument, bool, error) {
	key := vaultPath + "\x00" + relPath
	if doc, ok := m.pages[key]; ok {
		return doc, true, nil
	}
	if m.misses[key] {
		return PageDocument{}, false, nil
	}
	doc, found, err := m.source.Page(ctx, vaultPath, relPath)
	if err != nil {
		return PageDocument{}, false, err
	}
	if !found {
		m.misses[key] = true
		return PageDocument{}, false, nil
	}
	m.pages[key] = doc
	return doc, true, nil
}
