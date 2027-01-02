// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"path"
	"regexp"
	"strings"
)

var (
	// claudeDir matches a `~/.claude` directory operand.
	claudeDir = regexp.MustCompile(
		`^(~[^/]*|\$HOME|\$\{HOME\}|/Users/[^/]+|/home/[^/]+|/root)/\.claude/?$`)
)

// noReadHeads change directory rather than read one, so a `~/.claude` operand is not a read.
var noReadHeads = map[string]bool{"cd": true, "pushd": true, "popd": true}

// destructiveCommands destroy data outright.
var destructiveCommands = map[string]bool{
	"shred": true, "srm": true, "truncate": true, "dd": true, "mkfs": true, "diskutil": true,
}

// safeDeletePrefixes are the only trees an `rm` may touch.
var safeDeletePrefixes = []string{"/tmp/", "/private/tmp/"}

// FilesForm returns the form a file-shaped command takes, or "".
func FilesForm(argv []string) string {
	return filesForm(argv, argv)
}

// filesForm is FilesForm with the glob view of argv (maskQuotedBrackets) passed separately, so a
// quoted bracket is not read as a shell glob. globArgv falls back to argv when it is misaligned.
func filesForm(argv []string, globArgv []string) string {
	if len(argv) == 0 {
		return ""
	}
	name := path.Base(argv[0])
	rest := argv[1:]
	globRest := rest
	if len(globArgv) == len(argv) {
		globRest = globArgv[1:]
	}

	if wholeTreeRead(name, rest, globRest) {
		return "secret"
	}
	if !noReadHeads[name] {
		for _, operand := range NonLocationOperands(argv) {
			if claudeDir.MatchString(operand) {
				return "secret"
			}
		}
	}

	if name == "rm" {
		targets := make([]string, 0, len(rest))
		for _, arg := range rest {
			if !strings.HasPrefix(arg, "-") {
				targets = append(targets, arg)
			}
		}
		if len(targets) == 0 {
			return "irreversible-delete"
		}
		for _, target := range targets {
			safe := false
			for _, prefix := range safeDeletePrefixes {
				if strings.HasPrefix(target, prefix) {
					safe = true
					break
				}
			}
			// `rm -r /tmp/$X` expands to anything.
			if !safe || strings.Contains(target, "..") || strings.Contains(target, "$") {
				return "irreversible-delete"
			}
		}
		return ""
	}

	if destructiveCommands[name] {
		return "irreversible-delete"
	}
	if name == "find" {
		for _, arg := range rest {
			if arg == "-delete" {
				return "irreversible-delete"
			}
		}
	}

	for _, arg := range argv {
		if secretPathHits(arg) || GlobHitsSecret(arg) {
			return "secret"
		}
	}
	return ""
}
