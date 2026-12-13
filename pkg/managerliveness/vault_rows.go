// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import "context"

// VaultSubjectRow is the part of one goal or topic row this package reads.
//
// It is a two-field struct rather than the parent package's row type because
// `managerliveness` is imported BY `pkg` (via `pkg/fleetkeeper`), so it cannot
// import `pkg` back — the cycle is recorded in `pkg/answerreach/answerreach.go`.
// Declaring the narrow shape here is the same seam `pkg.VaultTaskRows` provides
// for the code that lives in `pkg` itself.
type VaultSubjectRow struct {
	// Title is the page's stem, which is how a subject is matched: the reference
	// compares the file name case-insensitively, so Title is compared that way too.
	Title string
	// DeferDate is the page's `defer_date` verbatim, empty when it carries none.
	// Verbatim, not parsed: the parser here owns the reference's date semantics and
	// a second one upstream would drift.
	DeferDate string
}

// VaultSubjectRows answers "what does the index hold for this vault", by the
// vault's PATH.
//
// ⚠️ The PATH, not a vault name: every caller here carries `--vault PATH` (see
// `run.go`), and the name is what `ListVault` filters on server-side. Resolving
// path → name belongs in the adapter that has the vault lister; doing it here
// would re-introduce the import cycle above.
//
// ⚠️ An unresolvable path, an unreachable index, or a vault no configured entry
// claims is an ERROR, never an empty slice. An empty slice reads as "no page
// here", which is the answer that leaves a stand-down standing — the fail-closed
// direction, and the one an outage must not be able to fake.
type VaultSubjectRows interface {
	// Rows returns one kind's rows for the vault rooted at vaultPath. kind is
	// `goal` or `topic`, the two tiers a subject page can live in.
	Rows(ctx context.Context, kind, vaultPath string) ([]VaultSubjectRow, error)
}
