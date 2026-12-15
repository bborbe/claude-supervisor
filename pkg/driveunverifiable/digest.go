// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package driveunverifiable

import (
	"os"
	"strings"
)

// WriteDigest mirrors `block` into the round's digest, replacing any earlier mirror.
//
// **Why the digest at all.** The round leaves TWO artifacts — the sweep reader's
// `<round>.digest` and this leg's `<round>.drive` — and a consumer may open either. Before
// this, only the `.drive` could ever carry the `UNVERIFIABLE` block, so a reader of the digest
// saw no block whether the fleet had rows or the leg had lost them: absence rendered as "nothing
// was unverifiable". Measured 2026-10-29 on round `T1358`: `grep -c UNVERIFIABLE` was 0 in both
// files while the script had produced rows.
//
// **The digest is still the sweep reader's file.** This is its one later write, delimited by the
// digest markers, so it is never mistaken for a sweep section and a re-run replaces it in place.
//
// Idempotent and atomic: a crash mid-write must not leave a partial digest that reads as a
// smaller fleet. Returns true when the file changed, false when the mirror was already current.
//
// ⚠️ **A failed mirror returns an error rather than succeeding quietly.** The block is printed
// to stdout before this is called, so the paste is never lost; the error is what lets the caller
// exit non-zero and the round say `unverifiable: mirror failed` instead of reading a lost digest
// mirror as a quiet round.
func WriteDigest(path, block string) (bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	body := string(raw)
	updated := strings.TrimRight(StripMirror(body), "\n") + "\n\n" + DigestRender(block) + "\n"
	if updated == body {
		return false, nil
	}
	tmp := path + ".tmp"
	// A failed write must not leave `<digest>.tmp` behind for the next run to read.
	defer func() { _ = os.Remove(tmp) }()
	if err := os.WriteFile(tmp, []byte(updated), 0o644); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return false, err
	}
	return true, nil
}
