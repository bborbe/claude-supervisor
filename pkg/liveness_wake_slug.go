// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"path/filepath"
	"regexp"
	"strings"
)

// nonSlugRun matches every run of characters the base transform collapses.
var nonSlugRun = regexp.MustCompile(`[^a-z0-9]+`)

// BaseSlug is `base_slug`: lowercase, every non-alphanumeric run to one dash,
// leading and trailing dashes trimmed. The wake resolves registrations by it, so it
// must stay byte-identical to the liveness reference's transform.
func BaseSlug(subject string) string {
	return strings.Trim(nonSlugRun.ReplaceAllString(strings.ToLower(subject), "-"), "-")
}

// cutRunes truncates to n runes, never bytes, so a multi-byte subject is not split.
func cutRunes(value string, n int) string {
	runes := []rune(value)
	if len(runes) <= n {
		return value
	}
	return string(runes[:n])
}

// ResolveFleetDir is the env override, else the default — `~/`-relative under home,
// or returned as-is when the default is already absolute. An absolute default is
// what the XDG-aware callers pass (`DefaultSessionMarkerDir`), and joining one onto
// home would produce `<home>/<home>/...`, a directory nothing writes.
func ResolveFleetDir(getenv func(string) string, env, fallback, home string) string {
	if dir := getenv(env); dir != "" {
		return dir
	}
	if filepath.IsAbs(fallback) {
		return fallback
	}
	return filepath.Join(home, strings.TrimPrefix(fallback, "~/"))
}
