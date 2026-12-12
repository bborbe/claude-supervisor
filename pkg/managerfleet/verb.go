// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"regexp"
	"strings"
)

// entity matches the HTML entity a pane renders for a non-breaking space.
var entity = regexp.MustCompile(`(?i)&(?:nbsp|#160|#xa0);`)

// NormalizeCloser is `normalize_closer()`: reduce a closer verb to a comparable
// form.
//
// Panes have emitted `👤 You: &nbsp;&nbsp;&nbsp;&nbsp;nothing`. The entity is
// TEXT, so a `HasPrefix("nothing")` missed it and a parked session was
// reclassified as an open question. Strip the entities and collapse whitespace so
// the comparison sees the verb rather than its padding.
func NormalizeCloser(text string) string {
	return strings.Join(strings.Fields(entity.ReplaceAllString(text, " ")), " ")
}

// parkedVerb is the one closer that names the event resuming the work. The
// trailing space is load-bearing: it is what makes `later (on …` a verb phrase
// rather than a prefix of some longer word.
const parkedVerb = "later (on "

// IsParkedVerb is `is_parked_verb()`: true when a closer names the event that
// resumes the work.
//
// `later (on <trigger>):` is a parked wait — until that event fires there is
// nothing for the operator to answer, so it is not an open gate regardless of
// age. Measured 2026-09-19: two such closers sat at the top of `Needs you` for
// over five hours, reported as neglect.
//
// Normalization runs first, so an entity-padded `later (on …)` still parks; the
// comparison is on the verb, not on how the pane rendered it.
func IsParkedVerb(detail string) bool {
	return strings.HasPrefix(NormalizeCloser(detail), parkedVerb)
}
