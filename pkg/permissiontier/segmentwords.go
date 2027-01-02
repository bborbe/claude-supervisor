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
	// envPattern matches a leading `NAME=value` assignment.
	envPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	// redirectPattern matches one redirect token, capturing the operator.
	// `>\|` is bash's clobber redirect (`>|file`): an output redirect like `>`.
	// The target may carry whitespace when it was quoted (`>|"/srv/nuke-prod/out file"`).
	redirectPattern = regexp.MustCompile(`^\d*(>\||>>?|<|&>>?|>&)(.*)$`)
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

// passthroughValueFlags are the passthrough wrappers' options whose next
// argument is a value, not the wrapped command (`timeout -s KILL brew …`).
var passthroughValueFlags = map[string]map[string]bool{
	"timeout":    {"-s": true, "--signal": true, "-k": true, "--kill-after": true},
	"nice":       {"-n": true, "--adjustment": true},
	"time":       {"-o": true, "--output": true, "-f": true, "--format": true},
	"caffeinate": {"-t": true, "-w": true},
	"exec":       {"-a": true},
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
	env, argv, _, writes, err := parseSegment(segment)
	if err != nil {
		return nil, nil, nil, err
	}
	return env, argv, writes, nil
}

// SegmentWordsClean is SegmentWords with the redirect targets left out of argv
// — the second, separate view the own-daemon brew form reads. No other rule
// reads it: every other check keeps the same argv SegmentWords returned on
// origin/master, redirect targets included.
func SegmentWordsClean(segment string) (map[string]string, []string, error) {
	_, _, cleanArgv, _, err := parseSegment(segment)
	if err != nil {
		return nil, nil, err
	}
	return map[string]string{}, cleanArgv, nil
}

// parseSegment returns the master argv (redirect targets at the tail), the clean
// argv (redirect targets removed by position), and the output writes.
func parseSegment(segment string) (map[string]string, []string, []string, []string, error) {
	toks, err := splitWords(segment)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	cleanToks, err := splitWordsClean(segment)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	kept := make([]string, 0, len(toks))
	cleanKept := make([]string, 0, len(toks))
	tail := make([]string, 0, 2)
	writes := make([]string, 0, 2)
	nextIsWrite := false
	skipCleanNext := false
	for tokenIndex, token := range toks {
		cleanToken := token
		if tokenIndex < len(cleanToks) {
			cleanToken = cleanToks[tokenIndex]
		}
		dropClean := skipCleanNext
		skipCleanNext = false
		if nextIsWrite {
			nextIsWrite = false
			// A leading redirect must not become argv[0].
			tail = append(tail, token)
			writes = append(writes, token)
		} else {
			// `x>~/f` is one shlex word: `x` plus a redirect.
			if idx := strings.IndexByte(token, '>'); idx >= 0 && !redirectPattern.MatchString(token) {
				kept = append(kept, token[:idx])
				token = token[idx:]
			}
			match := redirectPattern.FindStringSubmatch(token)
			if match == nil {
				kept = append(kept, token)
			} else {
				op := match[1]
				target := strings.TrimLeft(match[2], "&")
				isOutput := op != "<"
				if target == "" {
					nextIsWrite = isOutput
				} else if !fdOrDash.MatchString(target) {
					// Kept as an operand for the path checks, but at the END: a redirect written before the
					// command word (`> /dev/null git push --force …`) would otherwise become argv[0] and the
					// real command would never be classified.
					tail = append(tail, target)
					if isOutput {
						writes = append(writes, target)
					}
				}
			}
		}
		if !dropClean {
			words, needTarget := cleanTokenWords(cleanToken)
			cleanKept = append(cleanKept, words...)
			if needTarget {
				skipCleanNext = true
			}
		}
	}
	env, argv := stripSegmentWords(append(append([]string{}, kept...), tail...))
	cleanArgv := restoreWords(cleanSegmentWords(append([]string{}, cleanKept...)))
	return env, argv, cleanArgv, writes, nil
}

// stripSegmentWords is SegmentWords' keyword/env/passthrough stripping.
func stripSegmentWords(toks []string) (map[string]string, []string) {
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
	return env, toks
}

// cleanSegmentWords is stripSegmentWords for the clean view: it also expands
// `env -S <string>` so a quoted split-string cannot hide `brew install …`,
// and re-runs the keyword/env/passthrough stripping on the expanded words
// (`env -S 'FOO=1 nohup brew upgrade'` still reaches `brew upgrade`).
func cleanSegmentWords(toks []string) []string {
	for {
		for len(toks) > 0 && keywordWords[toks[0]] {
			toks = toks[1:]
		}
		for len(toks) > 0 && envPattern.MatchString(toks[0]) {
			toks = toks[1:]
		}
		for len(toks) > 0 && passthroughWords[toks[0]] {
			wrapper := toks[0]
			toks = toks[1:]
			for len(toks) > 0 {
				if passthroughValueFlags[wrapper][toks[0]] && len(toks) > 1 {
					toks = toks[2:]
					continue
				}
				if strings.HasPrefix(toks[0], "-") || durationPattern.MatchString(toks[0]) {
					toks = toks[1:]
					continue
				}
				break
			}
		}
		if len(toks) > 1 && path.Base(toks[0]) == "env" {
			expanded, err := expandEnvArgv(toks)
			if err != nil {
				// Keep the env word so ownDaemonInstallForm reports the command
				// unverifiable instead of dropping it.
				return toks
			}
			toks = expanded
			continue
		}
		return toks
	}
}

// cleanTokenWords splits a raw shlex word at any redirect operator embedded in
// it — `<`, `>`, `&>` and their doubled forms — returning the non-redirect
// words before it. needTarget reports a redirect whose target is the next
// token (`brew upgrade < /dev/null`, `brew upgrade >& /dev/null`).
func cleanTokenWords(token string) ([]string, bool) {
	if token == "" {
		return []string{""}, false
	}
	if strings.ContainsAny(token, " \t\n") {
		// splitWords only leaves whitespace inside a token when it was quoted. A token that
		// starts with a redirect operator (`>|"/srv/nuke-prod/out file"`) is still a redirect
		// whose quoted target carries the space; anything else is literal text.
		i := 0
		for i < len(token) && token[i] >= '0' && token[i] <= '9' {
			i++
		}
		if i >= len(token) || (token[i] != '<' && token[i] != '>' && token[i] != '&') {
			return []string{token}, false
		}
	}
	words := make([]string, 0, 1)
	rest := token
	for {
		idx := strings.IndexAny(rest, "<>")
		if idx < 0 {
			if rest != "" {
				words = append(words, rest)
			}
			return words, false
		}
		opStart := idx
		if idx > 0 && rest[idx-1] == '&' {
			opStart = idx - 1
		}
		prefix := rest[:opStart]
		if prefix != "" && !allDigits(prefix) {
			words = append(words, prefix)
		}
		j := opStart
		if j < len(rest) && rest[j] == '&' {
			j++
		}
		if j < len(rest) {
			j++
		}
		if j < len(rest) && rest[j] == rest[j-1] {
			j++
		}
		if j < len(rest) && rest[j] == '|' && rest[j-1] == '>' {
			// `>|` clobber redirect: the `|` is part of the operator, not the target.
			j++
		}
		if j < len(rest) && rest[j] == '&' && rest[j-1] == '>' {
			j++
		}
		next := strings.IndexAny(rest[j:], "<>")
		var target string
		if next < 0 {
			target = rest[j:]
			rest = ""
		} else {
			target = rest[j : j+next]
			rest = rest[j+next:]
		}
		if target == "" {
			if rest == "" {
				return words, true
			}
			continue
		}
		if rest == "" {
			return words, false
		}
	}
}

// allDigits reports whether s is a non-empty run of ASCII digits.
func allDigits(s string) bool {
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

// envSplitString returns the `-S` / `--split-string` string of an `env` invocation in the
// segment, if any, together with the arguments that follow it (env appends them to the command
// the split string names). env splits that string into words and runs them, so the classifier
// reads it as a command of its own (the master argv keeps it as one word and would miss the
// globs, exports and aliases inside it).
func envSplitString(seg string) (string, bool) {
	toks, err := splitWords(seg)
	if err != nil {
		return "", false
	}
	for i := 0; i < len(toks); i++ {
		if path.Base(toks[i]) != "env" {
			continue
		}
		args := toks[i+1:]
		for j := 0; j < len(args); j++ {
			arg := args[j]
			switch {
			case arg == "-S" || arg == "--split-string":
				if j+1 < len(args) {
					return joinSplitAndTrailing(args[j+1], args[j+2:]), true
				}
				return "", false
			case strings.HasPrefix(arg, "--split-string="):
				return joinSplitAndTrailing(strings.TrimPrefix(arg, "--split-string="), args[j+1:]), true
			case arg == "--":
				// `--` ends env's options: the rest is the command, not an env option.
				j = len(args)
			case strings.HasPrefix(arg, "--"):
				name, val, hasVal := arg, "", false
				if idx := strings.IndexByte(arg, '='); idx >= 0 {
					name, val, hasVal = arg[:idx], arg[idx+1:], true
				}
				if len(name) >= 3 && strings.HasPrefix("--split-string", name) {
					// GNU env accepts an unambiguous abbreviation (`--split`, `--spl`, …).
					if hasVal {
						return joinSplitAndTrailing(val, args[j+1:]), true
					}
					if j+1 < len(args) {
						return joinSplitAndTrailing(args[j+1], args[j+2:]), true
					}
					return "", false
				}
				if valueLongOption(name) && !hasVal {
					j++
				}
			case strings.HasPrefix(arg, "-") && len(arg) > 1:
				// Short flag cluster: -i, -u NAME, -uNAME, -C DIR, -S STRING, -iS STRING.
				// Only a bare -u/-C/-P consumes the next token; -uFOO does not.
				rest := arg[1:]
				for k := 0; k < len(rest); k++ {
					switch rest[k] {
					case 'S':
						if val := rest[k+1:]; val != "" {
							return joinSplitAndTrailing(val, args[j+1:]), true
						}
						if j+1 < len(args) {
							return joinSplitAndTrailing(args[j+1], args[j+2:]), true
						}
						return "", false
					case 'u', 'C', 'P':
						if k+1 == len(rest) && j+1 < len(args) {
							j++
						}
						k = len(rest)
					}
				}
			default:
				// The wrapped command word: stop scanning this env's args. The outer loop keeps
				// scanning, so a nested `env -i env -S '…'` still finds the inner env.
				j = len(args)
			}
		}
	}
	return "", false
}

// valueLongOption reports a GNU env long option that takes a value (`--unset`, `--chdir`,
// `--argv0`, and their unambiguous abbreviations), so its value token is not the command.
func valueLongOption(name string) bool {
	for _, full := range []string{"--unset", "--chdir", "--argv0"} {
		if len(name) >= 3 && strings.HasPrefix(full, name) {
			return true
		}
	}
	return false
}

// joinSplitAndTrailing joins the -S string and the arguments that follow it: env appends them
// to the command the split string names (`env -S 'git -C /srv/nuke-prod log' -p`).
func joinSplitAndTrailing(split string, trailing []string) string {
	if len(trailing) == 0 {
		return split
	}
	return split + " " + strings.Join(trailing, " ")
}

// expandEnvArgv expands an `env` invocation — its assignments, flags and the
// `-S` / `--split-string` string that env splits into words — to the command
// argv it runs. A non-env argv is returned unchanged.
func expandEnvArgv(argv []string) ([]string, error) {
	if len(argv) == 0 || path.Base(argv[0]) != "env" {
		return argv, nil
	}
	args := argv[1:]
	words := make([]string, 0, len(args))
	for i := 0; i < len(args); {
		arg := args[i]
		switch {
		case arg == "--":
			words = append(words, cleanWords(args[i+1:])...)
			return restoreWords(words), nil
		case arg == "-S" || arg == "--split-string":
			if i+1 >= len(args) {
				return nil, unverifiable("env %s with no string", arg)
			}
			split, err := splitWordsClean(restoreQuoted(args[i+1]))
			if err != nil {
				return nil, err
			}
			words = append(words, cleanWords(split)...)
			i += 2
		case strings.HasPrefix(arg, "--split-string="):
			split, err := splitWordsClean(restoreQuoted(strings.TrimPrefix(arg, "--split-string=")))
			if err != nil {
				return nil, err
			}
			words = append(words, cleanWords(split)...)
			i++
		case envPattern.MatchString(arg):
			i++
		case strings.HasPrefix(arg, "--"):
			if arg == "--unset" || arg == "--chdir" {
				i += 2
			} else {
				i++
			}
		case strings.HasPrefix(arg, "-") && len(arg) > 1:
			// Short flag cluster: -i, -u NAME, -C DIR, -S STRING, -iS STRING.
			consumedNext := false
			for j := 1; j < len(arg); j++ {
				switch arg[j] {
				case 'S':
					val := arg[j+1:]
					if val == "" {
						if i+1 >= len(args) {
							return nil, unverifiable("env -S with no string")
						}
						val = args[i+1]
						consumedNext = true
					}
					split, err := splitWordsClean(restoreQuoted(val))
					if err != nil {
						return nil, err
					}
					words = append(words, cleanWords(split)...)
					j = len(arg)
				case 'u', 'C', 'P':
					if j+1 >= len(arg) && i+1 < len(args) {
						consumedNext = true
					}
					j = len(arg)
				}
			}
			if consumedNext {
				i++
			}
			i++
		default:
			words = append(words, cleanWords(args[i:])...)
			return restoreWords(words), nil
		}
	}
	return restoreWords(words), nil
}

// cleanWords applies cleanTokenWords across a token list, dropping redirect
// targets from an env -S split string (`env -S 'brew upgrade 2>/dev/null'`).
func cleanWords(tokens []string) []string {
	out := make([]string, 0, len(tokens))
	skipNext := false
	for _, token := range tokens {
		if skipNext {
			skipNext = false
			continue
		}
		words, needTarget := cleanTokenWords(token)
		out = append(out, words...)
		if needTarget {
			skipNext = true
		}
	}
	return out
}

// stripRedirectTokens drops redirect operators and their targets from a raw
// token list, leaving the wrapper tokens a suffix scan needs while keeping
// redirect targets out of the own-daemon view.
func stripRedirectTokens(tokens []string) []string {
	out := make([]string, 0, len(tokens))
	skipNext := false
	for _, token := range tokens {
		if skipNext {
			skipNext = false
			continue
		}
		words, needTarget := cleanTokenWords(token)
		out = append(out, words...)
		if needTarget {
			skipNext = true
		}
	}
	return restoreWords(out)
}
