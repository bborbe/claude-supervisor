// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// PageDocument is one goal or topic page as vault-api serves it: the parsed
// frontmatter, the body after the closing `---` fence, and — for a topic — the
// members its `## Goals` section declares.
//
// Members is served rather than parsed here because vault-api already parses it
// for all three shapes the vault writes, and a second parser in this package is
// the client-side frontmatter parse the typed route exists to remove.
type PageDocument struct {
	Frontmatter map[string]any
	Body        string
	Members     []string
}

// PageReader reads one goal or topic page through vault-api.
//
// An interface, not a concrete client: this package cannot import `pkg` (the
// import runs the other way), so the caller injects the HTTP client. Nil means
// "no reader wired" — a one-shot test that drives a mode without a vault.
type PageReader interface {
	Page(ctx context.Context, kind, id string) (PageDocument, error)
}

// NewDiskPageReader reads goal and topic pages from a vault on disk.
//
// ⚠️ NOT for the daemon. The sweep gate reads through vault-api so that a sweep
// opens no goal or topic page from disk; this exists for the test fixtures that
// drive a vault they just wrote, where there is no server to ask. Wiring it into
// `Config.Pages` in production would silently restore the disk read the port
// exists to remove.
func NewDiskPageReader(vault string) PageReader {
	return diskPageReader{vault: vault}
}

type diskPageReader struct{ vault string }

// Page reads one goal or topic page and mirrors what vault-api serves: the
// frontmatter scalars the package reads, the body after the closing fence, and
// the topic's declared members in all three shapes.
func (d diskPageReader) Page(
	ctx context.Context, kind, id string,
) (PageDocument, error) {
	dir := "24 Goals"
	if kind == "topic" {
		dir = "23 Topics"
	}
	raw, err := os.ReadFile(filepath.Join(d.vault, dir, id+".md"))
	if err != nil {
		return PageDocument{}, err
	}
	text := string(raw)
	frontmatter := map[string]any{}
	if fmText, ok := SplitFrontmatter(text); ok {
		for _, key := range []string{"status", "page_type"} {
			if value := FMScalar(fmText, key); value != "" {
				frontmatter[key] = value
			}
		}
	}
	doc := PageDocument{Frontmatter: frontmatter, Body: bodyAfterFence(text)}
	if kind == "topic" {
		doc.Members = membersOfBody(text)
	}
	return doc, nil
}

// bodyAfterFence returns the markdown after the frontmatter's closing delimiter,
// with the fence and one newline stripped — the shape vault-api's `pageBody`
// produces.
func bodyAfterFence(raw string) string {
	lines := strings.SplitAfter(raw, "\n")
	if len(lines) == 0 || strings.TrimRight(lines[0], "\r\n") != "---" {
		return raw
	}
	offset := len(lines[0])
	for _, line := range lines[1:] {
		offset += len(line)
		if strings.TrimRight(line, "\r\n") == "---" {
			return strings.TrimPrefix(strings.TrimPrefix(raw[offset:], "\r"), "\n")
		}
	}
	return raw
}

// plainItemRe matches any bullet's text, so the three member shapes can be
// reduced after the checkbox and strikethrough filters.
var plainItemRe = regexp.MustCompile(`^\s*-\s+(.+)$`)

// membersOfBody parses a `## Goals` section the way vault-api does: a wikilink
// bullet, a plain-scalar bullet, and a nested item all declare members; a
// struck-through wikilink and a checkbox line do not.
func membersOfBody(raw string) []string {
	loc := goalsHeaderRe.FindStringIndex(raw)
	if loc == nil {
		return []string{}
	}
	section := raw[loc[1]:]
	for _, terminator := range []string{"\n## ", "\n# "} {
		if idx := strings.Index(section, terminator); idx >= 0 {
			section = section[:idx]
		}
	}
	members := make([]string, 0)
	for _, line := range strings.Split(section, "\n") {
		if checkboxRe.MatchString(line) {
			continue
		}
		hit := plainItemRe.FindStringSubmatch(line)
		if hit == nil {
			continue
		}
		text := strings.TrimSpace(hit[1])
		if strings.HasPrefix(text, "~~") {
			continue
		}
		if link := wikilinkRe.FindStringSubmatch(text); link != nil {
			members = append(members, strings.TrimSpace(link[1]))
			continue
		}
		if idx := strings.Index(text, " — "); idx >= 0 {
			text = text[:idx]
		}
		members = append(members, strings.TrimSpace(text))
	}
	return members
}

// pageOf reads one goal or topic page, returning the zero document when no
// reader is wired or the read fails.
//
// An error collapses to the zero document deliberately. The call sites are a
// table row's checkbox tally and a status label, never a decision, and the
// behaviour matches the file read this replaces: a page that cannot be read
// rendered as "0/0" and "in_progress" before, and a render that aborted on one
// page would drop the whole table.
func pageOf(ctx context.Context, cfg Config, kind, id string) PageDocument {
	if cfg.Pages == nil {
		return PageDocument{}
	}
	doc, err := cfg.Pages.Page(ctx, kind, id)
	if err != nil {
		return PageDocument{}
	}
	return doc
}

// scalarString renders one frontmatter value as the scalar a label needs.
//
// Frontmatter arrives as `map[string]any`, so a value can be a string, a number
// or a bool; `%v` covers all three and an absent key yields "".
func scalarString(value any) string {
	if value == nil {
		return ""
	}
	return fmt.Sprintf("%v", value)
}
