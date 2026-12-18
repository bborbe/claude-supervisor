// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"context"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
)

var (
	// taskLink captures the vault name and the vault-relative task path from a
	// closer's `📌 Task:` link.
	taskLink = regexp.MustCompile(`📌 Task: \[[^\]]*\]\(obsidian://open\?vault=([^&]+)&file=([^)]+)\)`)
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

// TaskStatusRows reads the vault-api task rows the closer lookup matches against.
//
// A read error answers nil rows: every link then resolves to "", which keeps the
// record an open gate rather than suppressing it — the same fail-closed answer a
// missing page gave before the conversion. Callers read it ONCE per pass and hand
// the rows to TaskStatusFromCloser for every record.
func TaskStatusRows(ctx context.Context, client pkg.VaultAPIClient) []pkg.VaultAPIRow {
	if client == nil {
		return nil
	}
	rows, err := client.ListFields(ctx, "task", []string{"vault", "path", "title", "status"})
	if err != nil {
		return nil
	}
	return rows
}

// TaskStatusFromCloser reads the `status:` of the vault task this session anchored,
// from the closer's own `📌 Task:` link, off the vault-api task rows.
//
// rows is the task projection the caller read once (TaskStatusRows). Returns ""
// when there is no anchor or no row matches — an empty row set is a valid
// "unresolvable" answer, which keeps the record an open gate rather than
// suppressing it.
func TaskStatusFromCloser(rec FeedRecord, lastText func(FeedRecord) string, rows []pkg.VaultAPIRow) string {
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
	vault, err := url.PathUnescape(m[1])
	if err != nil {
		vault = m[1]
	}
	rel, err := url.PathUnescape(m[2])
	if err != nil {
		rel = m[2]
	}
	// The link is transcript data — any session can write it — so a `..` segment must
	// never address a page outside the vault it names. The Python joins the same value
	// unguarded; this is a deliberate divergence, and it costs nothing because a real
	// `📌 Task:` link is always vault-relative.
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if part == ".." {
			return ""
		}
	}
	name := strings.TrimSuffix(filepath.Base(rel), ".md")
	if name == "" || name == "." || name == "/" {
		return ""
	}
	for _, row := range rows {
		if row.Vault != "" && vault != "" && row.Vault != vault {
			continue
		}
		rowName := row.Title
		if row.Path != "" {
			rowName = strings.TrimSuffix(filepath.Base(row.Path), ".md")
		}
		if rowName == name {
			return row.Status
		}
	}
	return ""
}
