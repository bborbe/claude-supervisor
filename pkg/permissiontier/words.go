// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import "strings"

// maskedBracket and maskedCloseBracket replace a quoted or escaped `[` / `]` in the glob view
// of a segment. The shell passes a quoted bracket literally, so it can start no glob — but
// splitWords strips the quotes, leaving the bracket indistinguishable from an unquoted one.
const (
	maskedBracket      = '\x1d'
	maskedCloseBracket = '\x1e'
)

// maskQuotedBrackets returns segment with every `[` and `]` inside quotes or after a backslash
// replaced by a placeholder byte, so the glob checks do not read it as a shell glob.
//
// Quotes are left in place and the byte length is unchanged, so splitting the masked segment
// yields the same tokens as the original — the glob view is parallel to argv, token for token.
// An unterminated quote or trailing backslash returns the segment unchanged: fail closed, the
// brackets stay globs.
func maskQuotedBrackets(segment string) string {
	var out strings.Builder
	out.Grow(len(segment))
	i := 0
	for i < len(segment) {
		c := segment[i]
		switch {
		case c == '\\':
			if i+1 >= len(segment) {
				return segment
			}
			out.WriteByte(c)
			out.WriteByte(maskBracket(segment[i+1]))
			i += 2
		case c == '\'':
			end := indexByteFrom(segment, '\'', i+1)
			if end < 0 {
				return segment
			}
			for k := i; k <= end; k++ {
				out.WriteByte(maskBracket(segment[k]))
			}
			i = end + 1
		case c == '"':
			end, err := skipDouble(segment, i+1)
			if err != nil {
				return segment
			}
			// ⚠️ Inside a double-quoted span, `$(...)` and backtick substitutions reset the
			// quoting context: their bodies are parsed as a fresh shell command, where a
			// bracket is an unquoted glob again. Leave those spans unmasked — masking them
			// turned `cat "$(echo .[a-z]etrc)"` from operator/secret into manager (measured
			// 2027-01-02). Only the literal text of the double-quoted string is masked.
			out.WriteByte('"')
			k := i + 1
			for k < end-1 {
				switch {
				case segment[k] == '\\' && k+1 < end-1:
					out.WriteByte(segment[k])
					out.WriteByte(segment[k+1])
					k += 2
				case hasPrefixAt(segment, k, "$("):
					_, next, err := readBalanced(segment, k+2, '(', ')')
					if err != nil {
						return segment
					}
					out.WriteString(segment[k:next])
					k = next
				case segment[k] == '`':
					closeIdx, err := findBacktick(segment, k+1)
					if err != nil {
						return segment
					}
					out.WriteString(segment[k : closeIdx+1])
					k = closeIdx + 1
				default:
					out.WriteByte(maskBracket(segment[k]))
					k++
				}
			}
			out.WriteByte('"')
			i = end
		default:
			out.WriteByte(c)
			i++
		}
	}
	return out.String()
}

// maskBracket replaces a bracket metacharacter with its glob-view placeholder.
func maskBracket(c byte) byte {
	switch c {
	case '[':
		return maskedBracket
	case ']':
		return maskedCloseBracket
	}
	return c
}

// splitWords is `shlex.split(s, comments=False, posix=True)`.
//
// Go has no stdlib equivalent, so this is written rather than imported. It is deliberately
// the same POSIX rule set the Python uses, because the classifier's verdicts are compared
// against the Python's: whitespace separates words; single quotes are literal to the closing
// quote; double quotes are literal except that a backslash escapes `"` `\` `$` and a
// backtick; outside quotes a backslash escapes the next character.
//
// An unterminated quote is an error, never a guess — the caller maps it to `operator`.
func splitWords(s string) ([]string, error) {
	return splitWordsMode(s, false)
}

// splitWordsClean splits the same way as splitWords but replaces quoted or
// backslash-escaped `<`, `>`, `&` and digits with placeholder bytes, so the
// clean redirect parser can tell `">"` (a literal word) from `>` (a redirect).
// restoreQuoted maps the placeholders back before any word leaves the clean view.
func splitWordsClean(s string) ([]string, error) {
	return splitWordsMode(s, true)
}

// encodeQuoted maps a quoted or escaped character to a placeholder byte.
func encodeQuoted(c byte) byte {
	switch c {
	case '<':
		return '\x10'
	case '>':
		return '\x11'
	case '&':
		return '\x12'
	}
	if c >= '0' && c <= '9' {
		return '\x13' + (c - '0')
	}
	return c
}

// restoreQuoted maps placeholder bytes back to the characters they stand for.
func restoreQuoted(s string) string {
	if !strings.ContainsAny(s, "\x10\x11\x12\x13\x14\x15\x16\x17\x18\x19\x1a\x1b\x1c") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\x10':
			b.WriteByte('<')
		case c == '\x11':
			b.WriteByte('>')
		case c == '\x12':
			b.WriteByte('&')
		case c >= '\x13' && c <= '\x1c':
			b.WriteByte('0' + (c - '\x13'))
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// restoreWords applies restoreQuoted to every token.
func restoreWords(words []string) []string {
	for i := range words {
		words[i] = restoreQuoted(words[i])
	}
	return words
}

func splitWordsMode(s string, mask bool) ([]string, error) {
	words := make([]string, 0, 8)
	var current strings.Builder
	started := false
	writeChar := func(c byte, quoted bool) {
		if mask && quoted {
			c = encodeQuoted(c)
		}
		current.WriteByte(c)
	}
	i := 0
	for i < len(s) {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n':
			if started {
				words = append(words, current.String())
				current.Reset()
				started = false
			}
			i++
		case c == '\'':
			started = true
			end := indexByteFrom(s, '\'', i+1)
			if end < 0 {
				return nil, unverifiable("cannot split segment: No closing quotation")
			}
			for k := i + 1; k < end; k++ {
				writeChar(s[k], true)
			}
			i = end + 1
		case c == '"':
			started = true
			j := i + 1
			closed := false
			for j < len(s) {
				if s[j] == '\\' && j+1 < len(s) && strings.ContainsRune(`"\$`+"`", rune(s[j+1])) {
					writeChar(s[j+1], true)
					j += 2
					continue
				}
				if s[j] == '"' {
					closed = true
					j++
					break
				}
				writeChar(s[j], true)
				j++
			}
			if !closed {
				return nil, unverifiable("cannot split segment: No closing quotation")
			}
			i = j
		case c == '\\':
			started = true
			if i+1 >= len(s) {
				// A trailing backslash: shlex raises on it, so this is unverifiable too.
				return nil, unverifiable("cannot split segment: No escaped character")
			}
			writeChar(s[i+1], true)
			i += 2
		default:
			started = true
			writeChar(c, false)
			i++
		}
	}
	if started {
		words = append(words, current.String())
	}
	return words, nil
}
