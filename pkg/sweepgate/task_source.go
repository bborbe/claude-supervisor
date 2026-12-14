// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"

	"github.com/bborbe/errors"
)

// ErrNoTaskSource is returned when a scan is attempted with no source wired.
//
// It is a distinct error rather than a nil-dereference because the failure it
// describes is a wiring defect: a daemon that reaches a scan without a source
// would otherwise render a frame over zero tasks, which reads as "this vault is
// empty" and is indistinguishable from a healthy quiet tick.
var ErrNoTaskSource = errors.New(context.Background(), "no task source wired")

// TaskPage is one task page as its record endpoint serves it: the decoded
// frontmatter and the body.
//
// Frontmatter stays a `map[string]any` rather than a typed struct because
// TaskFromPage is the single place that knows how a field maps to a Task. A typed
// projection here would be a second place for a renamed field to decode to its
// zero value silently.
type TaskPage struct {
	Frontmatter map[string]any
	Body        string
}

// TaskSource answers the sweep's task reads from the vault index instead of
// from the filesystem.
//
// It is declared HERE and implemented in package pkg because the dependency runs
// pkg → sweepgate: the HTTP client lives in pkg and sweepgate must not import it.
// The same split `flagged_rows_source.go` uses for the eligibility predicate.
//
// Both methods take the vault PATH, not its name, and the implementation derives
// the name. Config carries only the path, and doing the derivation in one place
// keeps every caller from re-deriving it — and from deriving it differently.
type TaskSource interface {
	// ListTasks returns every task row of the vault, sorted by name, with the
	// body-derived fields (ProgressHash, Met) left zero.
	//
	// Admission and the vault-wide status map read only frontmatter, so a caller
	// that needs just those answers must not pay for a body. That is the same
	// shallow-then-full split ReadTaskShallow makes on disk.
	//
	// ⚠️ An unreachable index is an ERROR, never an empty slice. An empty slice
	// reads as "this vault has no tasks", which would render a frame over
	// nothing — the fail-open direction SC3 forbids.
	ListTasks(ctx context.Context, vaultPath string) ([]Task, error)

	// TaskByID returns one row's complete Task — body-derived fields included —
	// from the shallow row the caller already holds. found is false when the
	// index does not know the row's id.
	//
	// It takes the shallow row rather than just an id because the record endpoint
	// serves neither the filename nor the mtime: a Task built from the page alone
	// would have to guess both, and a guessed filename silently drops the row from
	// every name-keyed comparison. The source enriches; the caller's row supplies
	// the two fields the page cannot.
	TaskByID(ctx context.Context, vaultPath string, shallow Task) (task Task, found bool, err error)
}
