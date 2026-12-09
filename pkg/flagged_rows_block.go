// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os"
	"regexp"
	"strings"
)

// This file is slice 1 of the `scripts/flagged-rows.py` → Go port: the block
// parsing every other predicate function reads. It mirrors `open-queue.py`'s
// `frontmatter()` / `field()` and `flagged-rows.py`'s `page_type()` byte-for-byte
// so a later slice can build `eligible()` and the rest on the same reading.

// flaggedFrontmatter is `open-queue.py`'s `FRONTMATTER`:
// `\A---\n(.*?)\n---\n` with DOTALL. It requires the file to START with `---\n`
// and close with `\n---\n` — a body that merely contains a `---` line is not a
// frontmatter block, which is the shape a whole-file line scan would misread.
var flaggedFrontmatter = regexp.MustCompile(`(?s)\A---\n(.*?)\n---\n`)

// flaggedKinds is `flagged-rows.py`'s `KIND_ORDER` key set — the page types a
// page may declare and still be its own kind.
var flaggedKinds = map[string]bool{"topic": true, "goal": true, "task": true}

// FlaggedReadText returns a file's text, or "" when it cannot be read — the port
// of `flagged-rows.py`'s `read_text()`. A missing or unreadable page reads as an
// empty string, which `FlaggedReadBlock` then turns into no block.
func FlaggedReadText(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(raw)
}

// FlaggedFrontmatter returns the leading frontmatter block, or "" when the text
// has none — the port of `open-queue.py`'s `frontmatter()`.
func FlaggedFrontmatter(text string) string {
	match := flaggedFrontmatter.FindStringSubmatch(text)
	if match == nil {
		return ""
	}
	return match[1]
}

// FlaggedReadBlock returns a page's frontmatter block, or "" when it cannot be
// read or carries none — the port of `flagged-rows.py`'s `read_block()`. The
// Python returns `None` for no block; callers there test truthiness, and "" is
// the Go equivalent.
func FlaggedReadBlock(path string) string {
	return FlaggedFrontmatter(FlaggedReadText(path))
}

// FlaggedField returns the first value of a scalar frontmatter key, or "" when
// the key is absent — the port of `open-queue.py`'s `field()`.
//
// ⚠️ The whitespace class is `[ \t]*`, never `\s*`: `\s` matches `\n`, so an
// empty `key:` would swallow the newline and capture the NEXT line as its value
// (`phase:` followed by `status: in_progress` would read `phase` as
// `status: in_progress`). The value is stripped of surrounding whitespace and
// then of a wrapping pair of `"` / `'`.
func FlaggedField(block, key string) string {
	pattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:[ \t]*(.*)$`)
	match := pattern.FindStringSubmatch(block)
	if match == nil {
		return ""
	}
	value := strings.TrimSpace(match[1])
	value = strings.Trim(value, `"`)
	value = strings.Trim(value, "'")
	return value
}

// FlaggedPageType returns the page's declared `page_type` when it is one of the
// three kinds, else the kind the caller already knows — the port of
// `flagged-rows.py`'s `page_type()`.
func FlaggedPageType(block, kind string) string {
	declared := strings.TrimSpace(FlaggedField(block, "page_type"))
	if flaggedKinds[declared] {
		return declared
	}
	return kind
}
