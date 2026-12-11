// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"path"
	"strings"
)

// gitValueOptions are the global options that take a separate value, so the next word is not the
// subcommand.
var gitValueOptions = map[string]bool{
	"-C": true, "-c": true, "--git-dir": true, "--work-tree": true, "--namespace": true,
}

// tagReadForcing are the flags that put `git tag` in listing or verify mode, so its operands are
// patterns or commits and never a name to create.
//
// ⚠️ The expansion guard is deliberately coarse, so it once refused
// `git tag --contains "$MERGE"` — a bounded read-only watcher run — and cost a 15-minute operator
// park for a question with no decision in it. A list-mode invocation cannot create or delete, and
// git itself rejects `-l` together with `-d`.
var tagReadForcing = []string{
	"--list", "--contains", "--no-contains", "--points-at", "--merged", "--no-merged", "--verify",
	"-l", "-v",
}

// tagReadForcingPrefix are the same flags in `--flag=value` form.
var tagReadForcingPrefix = []string{
	"--contains=", "--no-contains=", "--points-at=", "--merged=", "--no-merged=",
}

// GitSub returns the subcommand and its arguments for a git call, skipping global options, and
// whether argv is a git call at all.
func GitSub(argv []string) (string, []string, bool) {
	if len(argv) == 0 || path.Base(argv[0]) != "git" {
		return "", nil, false
	}
	i := 1
	for i < len(argv) && strings.HasPrefix(argv[i], "-") {
		if gitValueOptions[argv[i]] {
			i += 2
			continue
		}
		i++
	}
	if i >= len(argv) {
		return "", nil, false
	}
	return argv[i], argv[i+1:], true
}

// TagReadOnly reports whether a `git tag` invocation is a listing or a verify, so it cannot create
// or delete.
//
// Read-only in exactly two cases: a forcing listing/verify flag is present, which puts git in
// listing mode so an operand is a pattern or commit rather than a name to create; or there is no
// non-flag operand at all, so there is nothing to create.
//
// ⚠️ A modifier that only DECORATES a listing does not make one. Measured against git 2026-12-06:
// `git tag --ignore-case v9`, `--sort=-creatordate v8`, `--format=x v4`, `--column v7` and
// `--omit-empty v5` each CREATE the tag named by their operand.
func TagReadOnly(args []string) bool {
	for _, arg := range args {
		if containsString(tagReadForcing, arg) {
			return true
		}
		for _, prefix := range tagReadForcingPrefix {
			if strings.HasPrefix(arg, prefix) {
				return true
			}
		}
		// `-n<num>` is a listing modifier that takes an inline count.
		if strings.HasPrefix(arg, "-n") && len(arg) > 2 && isAllDigits(arg[2:]) {
			return true
		}
	}
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			return false
		}
	}
	return true
}

// isAllDigits reports whether s is one or more decimal digits.
func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// containsString reports whether values holds want.
func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
