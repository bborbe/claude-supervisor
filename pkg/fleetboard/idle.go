// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	// taskLink captures the vault-relative task path from a closer's `📌 Task:` link.
	taskLink = regexp.MustCompile(`📌 Task: \[[^\]]*\]\(obsidian://open\?vault=[^&]+&file=([^)]+)\)`)
	// statusLine captures the `status:` scalar from a page's frontmatter.
	statusLine = regexp.MustCompile(`(?m)^status:\s*(\S+)`)
)

// ReclassifyIdle re-derives an `idle` record from the transcript, because the Stop
// hook may predate the closer-panel rule.
//
// A closer that is absent, `nothing`, or a `later (on <trigger>):` parked wait is
// left as `idle` — it is genuinely idle and stays out of the gate list. A closer
// carrying a DIFFERENT ask than the one this session already posted must still
// reach the board, so the comparison is on the text the poster recorded rather than
// on "this session has a card".
func ReclassifyIdle(rec FeedRecord, fromTranscript func(FeedRecord) string, postedCloser func(string) string) FeedRecord {
	if rec.Kind != "idle" {
		return rec
	}
	ask := ""
	if fromTranscript != nil {
		ask = fromTranscript(rec)
	}
	// The Python's `_closer_line` normalizes before returning, so the prefix test and
	// the posted-closer equality below compare normalized text. The production
	// `pkg.CloserFromTranscript` returns raw text, so normalize here too — otherwise
	// an entity-padded or whitespace-varied `nothing` / echo closer is promoted into
	// an open question (chunked review, 2026-12-15, chunk 9).
	if ask != "" {
		ask = NormalizeCloser(ask)
	}
	if ask == "" || strings.HasPrefix(ask, "nothing") || IsParkedVerb(ask) {
		return rec
	}
	if postedCloser != nil && ask == postedCloser(rec.SessionID) {
		return rec
	}
	out := rec
	out.Kind = "question"
	out.Detail = ask
	return out
}

// TaskStatusFromCloser reads the `status:` of the vault task this session anchored,
// from the closer's own `📌 Task:` link — so no vault scan is needed.
//
// Returns "" when there is no anchor or the file is not on disk, which keeps the
// record an open gate rather than suppressing it.
func TaskStatusFromCloser(rec FeedRecord, lastText func(FeedRecord) string, vaultDirs []string) string {
	if lastText == nil {
		return ""
	}
	m := taskLink.FindStringSubmatch(lastText(rec))
	if m == nil {
		return ""
	}
	// PathUnescape, not QueryUnescape: the value is a URL PATH inside the obsidian
	// link, and QueryUnescape turns a literal `+` into a space where Python's
	// urllib.parse.unquote leaves it alone — a task title with a `+` would resolve to
	// a different file. The repo's other path decoders use PathUnescape for the same
	// reason (chunked review, 2026-12-14, chunk 9).
	rel, err := url.PathUnescape(m[1])
	if err != nil {
		rel = m[1]
	}
	// The link is transcript data — any session can write it — so a `..` segment must
	// never walk out of the vault it is joined under. The Python joins the same value
	// unguarded; this is a deliberate divergence, and it costs nothing because a real
	// `📌 Task:` link is always vault-relative.
	rel = filepath.Clean("/" + rel)
	if strings.HasPrefix(rel, "/..") {
		return ""
	}
	rel = strings.TrimPrefix(rel, "/")
	for _, vault := range sortedCopy(vaultDirs) {
		if status, ok := readStatus(filepath.Join(vault, rel+".md")); ok {
			return status
		}
	}
	return ""
}

// readStatus returns the `status:` scalar from a page's frontmatter, or ok=false.
func readStatus(path string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()

	buf := make([]byte, 4000)
	n, _ := f.Read(buf)
	head := string(buf[:n])
	if !strings.HasPrefix(head, "---") {
		return "", false
	}
	parts := strings.SplitN(head, "---", 3)
	if len(parts) < 3 {
		return "", false
	}
	m := statusLine.FindStringSubmatch(parts[1])
	if m == nil {
		return "", false
	}
	return strings.Trim(strings.TrimSpace(m[1]), `"'`), true
}
