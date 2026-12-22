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

	// Page returns one goal or topic page as the typed document the index serves.
	// found is false when the vault has no such page.
	//
	// It carries the typed `status` the index projects, the `body` and — for a
	// topic — the `members` its `## Goals` section declares, parsed by the index.
	// That is a parse removed as well as a disk read removed: the caller no longer
	// splits the fence or reads a frontmatter map for the status, and the three
	// shapes the vault writes (a wikilink bullet, a plain scalar, a nested item
	// that declares a task directly) are normalised in one place rather than
	// re-parsed here.
	//
	// ⚠️ A page that does not exist is found=false, NOT an error. A missing page is
	// a legitimate answer for a goal that no longer exists; an outage must stay
	// distinguishable, because reading one as the other is how a subject silently
	// loses its rows.
	Page(ctx context.Context, vaultPath, relPath string) (PageDocument, bool, error)
}

// PageDocument is one goal or topic page as the index serves it.
type PageDocument struct {
	// Status is the page's `status:` scalar, typed by the index.
	//
	// It is a field of its own rather than a frontmatter-map lookup so a goal row
	// renders its status without this package parsing the page's keys.
	Status string
	// Running is the page's `running:` value, typed by the index.
	Running bool
	// RunningSet reports whether the page carries a `running` key at all, so an
	// explicit `running: false` — a deliberate stand-down — stays distinguishable
	// from a page that never carried the key.
	RunningSet bool
	// OperatorFlagged reports an unfinished page, neither on hold nor deferred past
	// now, carrying the operator's own flag, which counts as running whatever `running` says.
	OperatorFlagged bool
	// QuietCheckExempt is the page's `quiet_check_exempt` reason — present when
	// managerquiet exempts the subject from the quiet stand-down check, empty when
	// the page carries no marker.
	QuietCheckExempt string
	// Body is the markdown after the closing `---` fence, starting at the page's
	// first non-frontmatter line — the shape `taskBody` gives a task.
	Body string
	// Members is a topic's declared `## Goals` members, parsed server-side. Empty
	// for a goal.
	Members []string
}
