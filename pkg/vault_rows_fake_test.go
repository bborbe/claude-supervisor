// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import "context"

// fakeVaultTaskRows serves a fixed row set per vault, for ONE kind, and an
// outage on demand.
//
// It is the seam the converted readers take instead of a vault directory: a spec
// writes rows and asserts the ROW answer, which is what proves the reader no
// longer derives its answer from a page it read itself.
//
// ⚠️ It is kind-aware. A kind-blind fake answers a `topic` list with task rows, so
// a reader that asked for the WRONG kind would pass every spec — the defect the
// kind-scoped list exists to prevent. `kind` is the kind these rows are served
// for; the zero value means `task`, which is what almost every spec wants, and a
// topic spec sets it explicitly (see `topicRows`).
type fakeVaultTaskRows struct {
	// rows is keyed by vault name. A vault absent from the map answers no rows,
	// which is a real vault with nothing in it rather than an error.
	rows map[string][]VaultAPIRow
	// kind is the kind `rows` is served for. "" means "task".
	kind string
	// byKind, when non-nil, serves a separate row set per kind and takes precedence
	// over rows. A reader that asks several kinds (the crashed-manager scan asks
	// goal and topic) needs this; a single-kind fixture leaves it nil.
	byKind map[string]map[string][]VaultAPIRow
	// err, when set, is returned for every call — the outage case a reader must
	// fail closed on.
	err error
	// calls records the `kind/vault` pairs asked for, so a spec can assert the
	// reader scoped its request instead of listing everything.
	calls []string
}

// taskRows is the convenience constructor for the common single-kind fixture.
func taskRows(vault string, rows ...VaultAPIRow) *fakeVaultTaskRows {
	return &fakeVaultTaskRows{rows: map[string][]VaultAPIRow{vault: rows}}
}

// ListVault returns this fake's rows when the asked kind is the kind it serves,
// and no rows for any other kind.
func (f *fakeVaultTaskRows) ListVault(
	_ context.Context,
	kind string,
	vault string,
) ([]VaultAPIRow, error) {
	f.calls = append(f.calls, kind+"/"+vault)
	if f.err != nil {
		return nil, f.err
	}
	served := f.kind
	if served == "" {
		served = "task"
	}
	if f.byKind != nil {
		return f.byKind[kind][vault], nil
	}
	if kind != served {
		return nil, nil
	}
	return f.rows[vault], nil
}
