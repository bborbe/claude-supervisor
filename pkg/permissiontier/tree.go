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
	// broadDir matches a directory whose whole-tree read reaches a credential: home itself, an
	// ancestor of home, or a directory that contains one of the credential paths.
	//
	// ⚠️ `~[^/]*`, not `~`: `~bborbe`, `~root`, `~+` and `~-` are all tilde words the shell
	// expands to a home (or a cwd), so each counts as home here. Measured 2026-11-19:
	// `grep -rh token ~bborbe` was `allowlist` while `grep -rh token ~` was `secret`.
	broadDir = regexp.MustCompile(
		`^(/|/Users|/home|/root|~[^/]*|\$HOME|\$\{HOME\}|/Users/[^/]+|/home/[^/]+)/?$` +
			`|^(~[^/]*|\$HOME|\$\{HOME\}|/Users/[^/]+|/home/[^/]+|/root)/` +
			`(\.claude|\.config|Library|\.local|\.local/share)/?$`)
	// recursiveFlag matches a short flag carrying r or R.
	recursiveFlag = regexp.MustCompile(`^-[A-Za-z]*[rR][A-Za-z]*$`)
	// globChar finds the first glob metacharacter.
	globChar = regexp.MustCompile(`[*?\[]`)
)

// treeReaders walk a tree by default.
var treeReaders = map[string]bool{
	"find": true, "du": true, "tree": true, "rg": true, "ag": true, "ack": true,
	"fd": true, "fdfind": true, "locate": true, "mdfind": true,
}

// greps are the readers whose recursion is opt-in.
var greps = map[string]bool{"grep": true, "egrep": true, "fgrep": true, "zgrep": true}

// globReaders are the commands that read whatever their path operands name.
var globReaders = map[string]bool{
	"cat": true, "head": true, "tail": true, "less": true, "more": true, "strings": true,
	"xxd": true, "od": true, "hexdump": true, "grep": true, "egrep": true, "fgrep": true,
	"zgrep": true, "jq": true, "wc": true, "file": true, "bat": true,
}

// grepShortValue are the short grep flags that consume a value.
const grepShortValue = "efmABCdD"

// grepLongValue are the long grep flags that consume a value.
var grepLongValue = map[string]bool{
	"--regexp": true, "--file": true, "--exclude-from": true, "--max-count": true,
	"--after-context": true, "--before-context": true, "--context": true, "--directories": true,
	"--devices": true, "--include": true, "--exclude": true, "--exclude-dir": true,
	"--binary-files": true, "--group-separator": true, "--label": true,
}

// IsRegexPattern reports whether a pattern-position token carries literal text, so it is a regex
// rather than a glob.
//
// ⚠️ Quotes are gone by here, so a quoted pattern and an unquoted shell glob look identical.
// Fail closed: a token with NO alphanumeric character (`*`, `.*`, `[[:space:]]`) is a shell glob
// that expands in the cwd — probe it as a path — while only a token carrying literal text
// (`down[^.]*hold`) is a pattern and stays unprobed.
//
// ⚠️ "No alphanumeric" is necessary but not sufficient: `^- \[ \]` is a regex with no literal
// text, and reading its `[` as a bracket glob made `grep -cE '^- \[ \]' f` a whole-tree read of
// `/`. Regex-only syntax no shell glob uses — an anchor (`^` at the start, `$` at the end) or a
// backslash escape — marks it as a pattern.
//
// ⚠️ An anchor must sit where a regex anchor sits. A bare `$` anywhere read the shell expansion
// `$*` as a pattern, leaving `grep $* f` unprobed though it expands to filenames — a fail-open.
func IsRegexPattern(token string) bool {
	for _, ch := range token {
		if isAlphanumeric(ch) {
			return true
		}
	}
	return strings.HasPrefix(token, "^") || strings.HasSuffix(token, "$") ||
		strings.Contains(token, "\\")
}

// PathGlob reports whether a pattern-position token is a shell PATH glob rather than a regex.
//
// ⚠️ A `/` alone does not make it a path: a regex alternation can contain one, and keeping it in
// the path list made the glob's `[` read as a directory part that matched broadDir — a read-only
// line count parked `secret`. An anchor or a backslash settles it as a pattern; only then is a `/`
// evidence of a directory component the shell would expand.
func PathGlob(token string) bool {
	if !strings.Contains(token, "/") {
		return false
	}
	return !(strings.HasPrefix(token, "^") || strings.HasSuffix(token, "$") ||
		strings.Contains(token, "\\"))
}

// GrepPathOperands returns grep's PATH operands, with the operand it treats as its PATTERN removed.
//
// A pattern is not a path: `grep -o "down[^.]*hold"` names no file, and probing the `[` in a regex
// class as a path glob read it as a whole-tree glob of home. `-e`/`--regexp` supply the pattern;
// `-f`/`--file` and `--exclude-from` supply a pattern FILE, which is a path and stays probed. The
// first positional is the pattern when it is not a shell PATH glob.
func GrepPathOperands(rest []string) []string {
	paths := make([]string, 0, len(rest))
	explicit := false
	i := 0
	for i < len(rest) {
		x := rest[i]
		if x == "--" {
			paths = append(paths, rest[i+1:]...)
			break
		}
		if strings.HasPrefix(x, "--") {
			name, val, hasEq := strings.Cut(x, "=")
			if name == "--regexp" || name == "--file" || name == "--exclude-from" {
				explicit = true
				if !hasEq {
					val = ""
					if i+1 < len(rest) {
						val = rest[i+1]
					}
					i++
				}
				if name == "--file" || name == "--exclude-from" ||
					PathGlob(val) || !IsRegexPattern(val) {
					paths = append(paths, val)
				}
			} else if !hasEq && grepLongValue[name] {
				i++ // this option's value (a count, or a filename pattern) is not a read
			}
			i++
			continue
		}
		if strings.HasPrefix(x, "-") && len(x) > 1 {
			for pos, ch := range x[1:] {
				if !strings.ContainsRune(grepShortValue, ch) {
					continue
				}
				inline := ""
				if 2+pos < len(x) {
					inline = x[2+pos:]
				}
				val := inline
				if val == "" {
					val = ""
					if i+1 < len(rest) {
						val = rest[i+1]
					}
					i++
				}
				if ch == 'e' || ch == 'f' {
					explicit = true
					// -f is always a file; an -e value is a path glob when it names one or is a bare
					// shell glob (no literal text), so it stays probed.
					if ch == 'f' || PathGlob(val) || !IsRegexPattern(val) {
						paths = append(paths, val)
					}
				}
				break
			}
			i++
			continue
		}
		paths = append(paths, x)
		i++
	}
	// The first positional is the pattern unless it is a shell PATH glob. A bare shell glob
	// (`grep *`) is left probed — the shell expands it in the cwd, so fail closed on that read.
	if !explicit && len(paths) > 0 && IsRegexPattern(paths[0]) && !PathGlob(paths[0]) {
		paths = paths[1:]
	}
	return paths
}

// GlobsBroad reports whether any candidate is a glob whose DIRECTORY PART is a broad directory.
func GlobsBroad(candidates []string) bool {
	for _, candidate := range candidates {
		loc := globChar.FindStringIndex(candidate)
		if loc == nil {
			continue
		}
		dir := path.Dir(candidate[:loc[0]] + "x")
		if dir == "." || dir == "" {
			dir = "/"
		}
		if broadDir.MatchString(dir) {
			return true
		}
	}
	return false
}

// WholeTreeRead reports whether the command reads a broad directory recursively, or globs into
// one.
//
// ⚠️ A recursive read of `~` reaches every credential file under it, so no single path in the
// command names a secret and a per-token check cannot fire: `grep -rh token ~` was `allowlist`
// until 2026-11-18 (`grep` is an entry), and the goal-wrangler would have allowed it.
func WholeTreeRead(name string, rest []string) bool {
	return wholeTreeRead(name, rest, rest)
}

// wholeTreeRead is WholeTreeRead with the glob view of rest (maskQuotedBrackets) passed
// separately. A quoted `[` … `]` is literal to the shell, so it can start no glob — the glob
// checks read globRest, and every other check keeps rest. A misaligned globRest falls back to
// rest — fail closed, the brackets stay globs.
func wholeTreeRead(name string, rest, globRest []string) bool {
	if len(globRest) != len(rest) {
		globRest = rest
	}
	operands := make([]string, 0, len(rest))
	for _, x := range rest {
		if !strings.HasPrefix(x, "-") {
			operands = append(operands, x)
		}
	}
	globOperands := make([]string, 0, len(globRest))
	for _, x := range globRest {
		if !strings.HasPrefix(x, "-") {
			globOperands = append(globOperands, x)
		}
	}
	if treeReaders[name] {
		// A search with no path walks the cwd, which this classifier cannot see; the caller's
		// rubric confines it, so only a NAMED broad path counts.
		for _, x := range operands {
			if broadDir.MatchString(x) {
				return true
			}
		}
		return false
	}
	recursive := false
	for _, x := range rest {
		if recursiveFlag.MatchString(x) || x == "--recursive" ||
			x == "--dereference-recursive" || strings.HasPrefix(x, "--directories=recurse") {
			recursive = true
			break
		}
	}
	if greps[name] && recursive {
		// A recursive grep reads every file under its path operands, so a NAMED broad dir and a
		// glob into one both count.
		paths := GrepPathOperands(globRest)
		for _, x := range paths {
			if broadDir.MatchString(x) {
				return true
			}
		}
		return GlobsBroad(paths)
	}
	if name == "ls" && recursive {
		if len(operands) == 0 {
			return true
		}
		for _, x := range operands {
			if broadDir.MatchString(x) {
				return true
			}
		}
		return false
	}
	if globReaders[name] {
		candidates := globOperands
		if greps[name] {
			candidates = GrepPathOperands(globRest)
		}
		return GlobsBroad(candidates)
	}
	return false
}

// isAlphanumeric reports a letter or digit.
func isAlphanumeric(ch rune) bool {
	return (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
}
