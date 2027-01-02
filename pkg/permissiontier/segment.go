// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"strings"
)

// matchHeredoc reads `<<DELIM`, `<<-DELIM` and `<<'DELIM'` at s[i], and reports how much it
// consumed. Hand-written rather than a regexp: RE2 has no backreferences, and the delimiter's
// closing quote must be the one that opened it.
func matchHeredoc(s string, i int) (delim string, stripTab, quoted bool, length int, ok bool) {
	if !hasPrefixAt(s, i, "<<") {
		return "", false, false, 0, false
	}
	j := i + 2
	if j < len(s) && s[j] == '-' {
		stripTab = true
		j++
	}
	for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
		j++
	}
	quote := byte(0)
	if j < len(s) && (s[j] == '\'' || s[j] == '"') {
		quote = s[j]
		quoted = true
		j++
	}
	start := j
	if j >= len(s) || !isIdentStart(s[j]) {
		return "", false, false, 0, false
	}
	j++
	for j < len(s) && isIdentPart(s[j]) {
		j++
	}
	delim = s[start:j]
	if quote != 0 {
		if j >= len(s) || s[j] != quote {
			return "", false, false, 0, false
		}
		j++
	}
	return delim, stripTab, quoted, j - i, true
}

// isIdentStart reports a shell identifier's first character.
func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

// isIdentPart reports a shell identifier's later characters.
func isIdentPart(c byte) bool { return isIdentStart(c) || (c >= '0' && c <= '9') }

// Heredoc is one heredoc body, its quoting and the segment it feeds.
type Heredoc struct {
	Body    string
	Quoted  bool
	Segment int
}

// LexResult is what Lex produces.
type LexResult struct {
	// Segments are simple-command strings, substitutions replaced by the word `__SUBST__`.
	Segments []string
	// Nested are command texts found in `$(…)`, backticks, `<(…)` / `>(…)`.
	Nested []string
	// Heredocs are every heredoc, in source order.
	Heredocs []Heredoc
}

// isRedirectAmp reports whether the ampersand at i belongs to a redirection (`2>&1`, `&>file`,
// `>&2`) rather than separating commands.
func isRedirectAmp(s string, i int) bool {
	if i > 0 && (s[i-1] == '<' || s[i-1] == '>') {
		return true
	}
	return i+1 < len(s) && s[i+1] == '>'
}

// bufEndsWithUnescapedGt reports whether the segment buffer ends with a `>` that is not escaped
// — an even number of backslashes before it, since `\\>` is a literal backslash followed by a
// redirect. It is the left side of bash's clobber redirect `>|`.
func bufEndsWithUnescapedGt(b string) bool {
	if !strings.HasSuffix(b, ">") {
		return false
	}
	n := 0
	for k := len(b) - 2; k >= 0 && b[k] == '\\'; k-- {
		n++
	}
	return n%2 == 0
}

// Lex splits cmd into segments, nested command texts and heredocs.
//
// A shape it cannot take apart raises ErrUnverifiable, which the caller maps to `operator`:
// an unterminated quote or heredoc, ANSI-C quoting, an expansion as the command word.
func Lex(cmd string) (LexResult, error) {
	result := LexResult{Segments: []string{}, Nested: []string{}, Heredocs: []Heredoc{}}
	var buf strings.Builder
	type pendingHeredoc struct {
		delim    string
		stripTab bool
		quoted   bool
		segment  int
	}
	pending := []pendingHeredoc{}
	n := len(cmd)
	atWordStart := true

	endSegment := func() {
		text := strings.TrimSpace(buf.String())
		if text != "" {
			result.Segments = append(result.Segments, text)
		}
		buf.Reset()
	}

	i := 0
	for i < n {
		c := cmd[i]
		switch {
		case c == '\\':
			if i+1 < n && cmd[i+1] == '\n' {
				i += 2 // line continuation
				continue
			}
			if i+1 < n {
				buf.WriteString(cmd[i : i+2])
			} else {
				buf.WriteByte(c)
			}
			i += 2
			atWordStart = false
			continue
		case hasPrefixAt(cmd, i, "$'") || hasPrefixAt(cmd, i, `$"`):
			// ANSI-C / locale quoting: `git $'push' --force` is `git push --force` to bash but
			// `$push` to shlex, so the subcommand check would never see it.
			return LexResult{}, unverifiable("ANSI-C or locale quoting ($'…' / $\"…\")")
		case c == '\'':
			k := indexByteFrom(cmd, '\'', i+1)
			if k < 0 {
				return LexResult{}, unverifiable("unterminated single quote")
			}
			buf.WriteString(cmd[i : k+1])
			i = k + 1
			atWordStart = false
			continue
		case c == '"':
			k, err := skipDouble(cmd, i+1)
			if err != nil {
				return LexResult{}, err
			}
			more, err := nestedInDouble(cmd, i+1, k-1)
			if err != nil {
				return LexResult{}, err
			}
			result.Nested = append(result.Nested, more...)
			buf.WriteString(cmd[i:k])
			i = k
			atWordStart = false
			continue
		case c == '#' && atWordStart:
			k := strings.IndexByte(cmd[i:], '\n')
			if k < 0 {
				i = n
			} else {
				i += k
			}
			continue
		case hasPrefixAt(cmd, i, "$(("):
			inner, next, err := readBalanced(cmd, i+3, '(', ')')
			if err != nil {
				return LexResult{}, err
			}
			// Arithmetic can embed `$(…)` / backticks.
			more, err := nestedInDouble(inner, 0, len(inner))
			if err != nil {
				return LexResult{}, err
			}
			result.Nested = append(result.Nested, more...)
			buf.WriteString("$__SUBST__")
			i = next
			atWordStart = false
			continue
		case hasPrefixAt(cmd, i, "$(") || hasPrefixAt(cmd, i, "<(") || hasPrefixAt(cmd, i, ">("):
			inner, next, err := readBalanced(cmd, i+2, '(', ')')
			if err != nil {
				return LexResult{}, err
			}
			result.Nested = append(result.Nested, inner)
			buf.WriteString("$__SUBST__")
			i = next
			atWordStart = false
			continue
		case c == '`':
			k, err := findBacktick(cmd, i+1)
			if err != nil {
				return LexResult{}, err
			}
			result.Nested = append(result.Nested, cmd[i+1:k])
			buf.WriteString("$__SUBST__")
			i = k + 1
			atWordStart = false
			continue
		case hasPrefixAt(cmd, i, "<<<"):
			// Only reachable OUTSIDE quotes, so this is a real here-string operator: the
			// quoted form (`grep '<<<'`) never reaches this branch. Marked in the segment
			// stream the same way `__SUBST__` marks a substitution, so the classifier can read
			// the fact off the parse instead of re-scanning for it.
			buf.WriteString("__HERESTRING__ ")
			i += 3
			continue
		}

		if delim, stripTab, quoted, length, ok := matchHeredoc(cmd, i); ok {
			pending = append(pending, pendingHeredoc{
				delim:    delim,
				stripTab: stripTab,
				quoted:   quoted,
				segment:  len(result.Segments),
			})
			buf.WriteString(" ")
			i += length
			continue
		}

		if c == '\n' {
			endSegment()
			i++
			atWordStart = true
			for _, one := range pending {
				var body []string
				for {
					if i >= n {
						return LexResult{}, unverifiable("unterminated heredoc %s", one.delim)
					}
					k := strings.IndexByte(cmd[i:], '\n')
					var line string
					if k < 0 {
						line = cmd[i:]
						i = n
					} else {
						line = cmd[i : i+k]
						i += k + 1
					}
					probe := line
					if one.stripTab {
						probe = strings.TrimLeft(line, "\t")
					}
					if probe == one.delim {
						break
					}
					body = append(body, line)
				}
				result.Heredocs = append(result.Heredocs, Heredoc{
					Body: strings.Join(body, "\n"), Quoted: one.quoted, Segment: one.segment,
				})
			}
			pending = nil
			continue
		}

		// `>|` is bash's clobber redirect, not a pipe: a `|` right after an UNESCAPED `>` stays
		// in the segment so the redirect parser sees the write target. The previous character is
		// read from the segment buffer, so a backslash-newline line continuation between `>` and
		// `|` still counts as clobber; an escaped `\>` is a literal word, so the `|` after it is
		// still a pipe (`echo x \>|git push --force`).
		if (c == '|' && !bufEndsWithUnescapedGt(buf.String())) ||
			strings.ContainsRune(";()", rune(c)) || (c == '&' && !isRedirectAmp(cmd, i)) {
			endSegment()
			step := 1
			for _, pair := range []string{"&&", "||", "|&", ";;"} {
				if hasPrefixAt(cmd, i, pair) {
					step = 2
					break
				}
			}
			i += step
			atWordStart = true
			continue
		}

		buf.WriteByte(c)
		atWordStart = c == ' ' || c == '\t'
		i++
	}
	if len(pending) > 0 {
		return LexResult{}, unverifiable("unterminated heredoc %s", pending[0].delim)
	}
	endSegment()
	return result, nil
}
