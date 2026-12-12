// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import "context"

// fakeVaultTaskRows serves a fixed row set per vault, and an outage on demand.
//
// It is the seam the converted readers take instead of a vault directory: a spec
// writes rows and asserts the ROW answer, which is what proves the reader no
// longer derives its answer from a page it read itself.
type fakeVaultTaskRows struct {
	// rows is keyed by vault name. A vault absent from the map answers no rows,
	// which is a real vault with nothing in it rather than an error.
	rows map[string][]VaultAPIRow
	// err, when set, is returned for every call — the outage case a reader must
	// fail closed on.
	err error
	// calls records the vault names asked for, so a spec can assert the reader
	// scoped its request instead of listing everything.
	calls []string
}

// ListVault returns the vault's rows, or the configured outage.
func (f *fakeVaultTaskRows) ListVault(
	_ context.Context,
	_ string,
	vault string,
) ([]VaultAPIRow, error) {
	f.calls = append(f.calls, vault)
	if f.err != nil {
		return nil, f.err
	}
	return f.rows[vault], nil
}
