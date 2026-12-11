// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import "strings"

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
	words := make([]string, 0, 8)
	var current strings.Builder
	started := false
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
			current.WriteString(s[i+1 : end])
			i = end + 1
		case c == '"':
			started = true
			j := i + 1
			closed := false
			for j < len(s) {
				if s[j] == '\\' && j+1 < len(s) && strings.ContainsRune(`"\$`+"`", rune(s[j+1])) {
					current.WriteByte(s[j+1])
					j += 2
					continue
				}
				if s[j] == '"' {
					closed = true
					j++
					break
				}
				current.WriteByte(s[j])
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
			current.WriteByte(s[i+1])
			i += 2
		default:
			started = true
			current.WriteByte(c)
			i++
		}
	}
	if started {
		words = append(words, current.String())
	}
	return words, nil
}
