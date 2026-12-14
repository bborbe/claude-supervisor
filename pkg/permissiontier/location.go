// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"path"
	"strings"
)

// gitLocationOptions set a working directory; they read nothing under it.
var gitLocationOptions = []string{"-C", "--git-dir", "--work-tree"}

// gitValueOpts take a separate value, so the scan must skip two tokens.
var gitValueOpts = []string{
	"-C", "--git-dir", "--work-tree", "-c", "--config-env", "--exec-path", "--namespace",
}

// GitSubcommandIndex is the index of git's subcommand in rest, skipping the global options that
// precede it.
func GitSubcommandIndex(rest []string) int {
	i := 0
	for i < len(rest) {
		token := rest[i]
		if !strings.HasPrefix(token, "-") || token == "--" {
			return i
		}
		if strings.HasPrefix(token, "--") && strings.Contains(token, "=") {
			i++
		} else if containsString(gitValueOpts, token) {
			i += 2
		} else {
			i++
		}
	}
	return i
}

// NonLocationOperands is argv[1:] with git's GLOBAL location options and their values removed.
//
// `git -C <dir>` sets a working directory; it reads nothing under `<dir>`. Matching that operand
// against the `~/.claude` pattern parked `git -C ~/.claude branch -r`, `hash-object` and `grep` as
// operator-tier `secret` — commands that print no credential at all.
//
// ⚠️ Only the global prefix is stripped. `-C` after the subcommand means something else:
// `git commit -C <commit>` reuses a message and `git diff -C` takes no value at all, so stripping
// it there swallowed a real operand — `git diff -C ~/.claude` names a path under `~/.claude` and
// read `manager` because the path was consumed as `-C`'s value.
func NonLocationOperands(argv []string) []string {
	if len(argv) == 0 {
		return nil
	}
	rest := argv[1:]
	if path.Base(argv[0]) != "git" {
		return rest
	}
	// ⚠️ Clamped: GitSubcommandIndex advances by TWO for a value-taking option, so a value option
	// as the FINAL token returns an index one past the list. Unclamped, the scan below reads past
	// the end on a perfectly valid command.
	end := GitSubcommandIndex(rest)
	if end > len(rest) {
		end = len(rest)
	}
	out := make([]string, 0, len(rest))
	i := 0
	for i < end {
		token := rest[i]
		if containsString(gitLocationOptions, token) {
			i += 2 // the option and the directory it names
			continue
		}
		if strings.HasPrefix(token, "--git-dir=") || strings.HasPrefix(token, "--work-tree=") ||
			(strings.HasPrefix(token, "-C") && token != "-C") {
			i++ // glued form: the option carries its own value
			continue
		}
		out = append(out, token)
		i++
	}
	return append(out, rest[end:]...)
}
