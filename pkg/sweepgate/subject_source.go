// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"

	"github.com/bborbe/errors"
)

// ErrNoSubjectSource is returned when a goal or topic listing is attempted with
// no source wired.
//
// It is a distinct error rather than an empty list because the two answers are
// opposite: an empty list means "this vault declares no such page", which is a
// legitimate refusal, while a missing source means the caller does not know.
// Conflating them would make a wiring defect read as a vault with no subjects.
var ErrNoSubjectSource = errors.New(context.Background(), "no subject source wired")

// SubjectKind names the two page kinds a subject can be.
//
// It is a string rather than an int so the value that reaches an index client is
// the same one the caller wrote — a swapped enum would silently list goals where
// topics were asked for, and the refusal would name the wrong folder.
const (
	// SubjectKindGoal is a page under `24 Goals/`.
	SubjectKindGoal = "goal"
	// SubjectKindTopic is a page under `23 Topics/`.
	SubjectKindTopic = "topic"
)

// SubjectSource answers "which subjects does this vault declare".
//
// It exists for the two armed slug lookups, which have to know whether a goal or
// topic page exists before they can refuse an arm. It is declared here and
// implemented in package pkg for the same reason TaskSource is: the HTTP client
// lives in pkg and this package must not import it.
type SubjectSource interface {
	// ListSubjects returns every page name of one kind, without its `.md`.
	//
	// ⚠️ An unreachable index is an ERROR, never an empty list — see
	// ErrNoSubjectSource. Both callers refuse on this answer, so an empty list
	// would turn an outage into "no page here", which is a refusal that names the
	// wrong cause.
	ListSubjects(ctx context.Context, vaultPath, kind string) ([]string, error)

	// Page returns one page's raw markdown by its vault-relative path (for
	// example `23 Topics/Echo Sky Run.md`). found is false when the vault has no
	// such page.
	//
	// It exists because the sweep reads three things off a goal or topic page that
	// are BODY content — a `# Success Criteria` tally, a `# Completion Gate`
	// tally, and a topic's `## Goals` section — and the index serves the whole
	// file. That is a disk read removed, not a parse removed: the caller still
	// splits the frontmatter fence itself, which is why this does not by itself
	// satisfy a "zero direct frontmatter parsing" criterion.
	//
	// ⚠️ A page that does not exist is found=false, NOT an error. A missing page is
	// a legitimate answer for a goal that no longer exists; an outage must stay
	// distinguishable, because reading one as the other is how a subject silently
	// loses its rows.
	Page(ctx context.Context, vaultPath, relPath string) (content string, found bool, err error)
}
