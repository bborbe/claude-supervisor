// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"path/filepath"
	"regexp"
	"strings"
)

// This file is slice 6 of the `scripts/flagged-rows.py` → Go port: the launcher
// path helpers `_beside()` and `_sibling()`.

// FlaggedBesideLauncher resolves a page-supplied launcher — the port of
// `_beside()`. A value containing `/` is used as-is (tilde-expanded); a bare name
// sits beside the arm's launcher, i.e. in base's directory. base is the launcher
// of the arm doing the resolving, never a worker/manager fallback.
func FlaggedBesideLauncher(value, base string) string {
	if strings.Contains(value, "/") {
		return expandTilde(value)
	}
	trimmedBase := strings.TrimSpace(base)
	if trimmedBase == "" {
		return value
	}
	return filepath.Join(filepath.Dir(expandTilde(trimmedBase)), value)
}

// FlaggedSiblingLauncher derives a sibling launcher path — the port of
// `_sibling()`, the compatibility rung. stripPattern is a regex removed from the
// end of the basename; add is appended unless the stripped base already ends in it.
func FlaggedSiblingLauncher(path, stripPattern, add string) string {
	head, base := filepath.Split(path)
	base = regexp.MustCompile(stripPattern + "$").ReplaceAllString(base, "")
	if strings.HasSuffix(base, add) {
		return path
	}
	return filepath.Join(head, base+add)
}
