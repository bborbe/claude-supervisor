// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"regexp"
	"strings"
)

var (
	// envPattern matches a leading `NAME=value` assignment.
	envPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	// redirectPattern matches one redirect token, capturing the operator.
	redirectPattern = regexp.MustCompile(`^\d*(>>?|<|&>>?|>&)(\S*)$`)
	// fdOrDash matches a bare file descriptor or `-`, which is not a path to check.
	fdOrDash = regexp.MustCompile(`^(\d+|-)$`)
	// durationPattern matches a passthrough's numeric operand, e.g. `timeout 30`.
	durationPattern = regexp.MustCompile(`^\d+[smhd]?$`)
)

// passthroughWords are commands that only change HOW the next command runs.
var passthroughWords = map[string]bool{
	"command": true, "builtin": true, "nohup": true, "time": true, "exec": true,
	"nice": true, "caffeinate": true, "timeout": true,
}

// keywordWords are shell keywords a segment may open with.
var keywordWords = map[string]bool{
	"if": true, "then": true, "elif": true, "else": true, "do": true,
	"while": true, "until": true, "!": true, "{": true, "}": true,
}

// SegmentWords returns the environment, the argv and the output-redirect targets for one
// segment.
//
// A redirect is dropped as an operator but its TARGET is kept as an argument AND recorded as a
// write, so the path checks see it: `echo k >~/.ssh/authorized_keys` must not lose `~/.ssh/`
// with the `>`, and `echo x > ~/.claude/settings.json` is a write, not a read.
func SegmentWords(segment string) (map[string]string, []string, []string, error) {
	env, argv, writes, _, err := SegmentWordsWithRedirects(segment)
	return env, argv, writes, err
}

// SegmentWordsWithRedirects is SegmentWords plus the redirect targets it kept as
// trailing operands, so a caller that reads operands (the own-daemon brew form)
// can tell a redirect target from a real cask operand: `brew upgrade >/dev/null`
// names no cask, it redirects output.
func SegmentWordsWithRedirects(
	segment string,
) (map[string]string, []string, []string, []string, error) {
	toks, err := splitWords(segment)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	kept := make([]string, 0, len(toks))
	writes := make([]string, 0, 2)
	redirects := make([]string, 0, 2)
	nextIsRedirect := false
	nextIsOutput := false
	for _, token := range toks {
		if nextIsRedirect {
			nextIsRedirect = false
			redirects = append(redirects, token)
			if nextIsOutput {
				writes = append(writes, token)
			}
			continue
		}
		// `x>~/f` is one shlex word: `x` plus a redirect.
		if idx := strings.IndexByte(token, '>'); idx >= 0 && !redirectPattern.MatchString(token) {
			kept = append(kept, token[:idx])
			token = token[idx:]
		}
		match := redirectPattern.FindStringSubmatch(token)
		if match == nil {
			kept = append(kept, token)
			continue
		}
		op := match[1]
		target := strings.TrimLeft(match[2], "&")
		isOutput := op != "<"
		if target == "" {
			nextIsRedirect = true
			nextIsOutput = isOutput
			continue
		}
		if fdOrDash.MatchString(target) {
			continue
		}
		redirects = append(redirects, target)
		if isOutput {
			writes = append(writes, target)
		}
	}
	toks = kept

	for len(toks) > 0 && keywordWords[toks[0]] {
		toks = toks[1:]
	}
	env := map[string]string{}
	for len(toks) > 0 && envPattern.MatchString(toks[0]) {
		key, value, _ := strings.Cut(toks[0], "=")
		env[key] = value
		toks = toks[1:]
	}
	for len(toks) > 0 && passthroughWords[toks[0]] {
		toks = toks[1:]
		// `timeout 30 …`, `nice -n 5 …`
		for len(toks) > 0 && (strings.HasPrefix(toks[0], "-") || durationPattern.MatchString(toks[0])) {
			toks = toks[1:]
		}
	}
	if len(toks) > 1 && toks[0] == "env" {
		toks = toks[1:]
		for len(toks) > 0 && (envPattern.MatchString(toks[0]) || strings.HasPrefix(toks[0], "-")) {
			if envPattern.MatchString(toks[0]) {
				key, value, _ := strings.Cut(toks[0], "=")
				env[key] = value
			}
			toks = toks[1:]
		}
		if len(toks) == 0 {
			// `env -i` with no command: keep the word so the secret check sees a dump.
			toks = []string{"env"}
		}
	}
	return env, toks, writes, redirects, nil
}

// stripRedirectTokens drops redirect operators and their targets from a raw
// token list, leaving the wrapper tokens a suffix scan needs while keeping
// redirect targets out of the argument list.
func stripRedirectTokens(tokens []string) []string {
	out := make([]string, 0, len(tokens))
	skipNext := false
	for _, token := range tokens {
		if skipNext {
			skipNext = false
			continue
		}
		if idx := strings.IndexByte(token, '>'); idx >= 0 && !redirectPattern.MatchString(token) {
			if prefix := token[:idx]; prefix != "" {
				out = append(out, prefix)
			}
			token = token[idx:]
		}
		match := redirectPattern.FindStringSubmatch(token)
		if match == nil {
			out = append(out, token)
			continue
		}
		if match[2] == "" {
			skipNext = true
		}
	}
	return out
}
