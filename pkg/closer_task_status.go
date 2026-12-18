// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
)

// closerTaskLink captures the vault name and the vault-relative task path from a
// closer's `📌 Task:` link.
var closerTaskLink = regexp.MustCompile(`📌 Task: \[[^\]]*\]\(obsidian://open\?vault=([^&]+)&file=([^)]+)\)`)

// TaskStatusRows reads the vault-api task rows a closer's anchored-task status
// lookup matches against.
//
// A read error answers nil rows: every link then resolves to "", which keeps the
// record an open gate rather than suppressing it — the fail-closed answer a
// missing page gave before the conversion. Callers read it ONCE per pass and hand
// the rows to TaskStatusFromCloserText for every record.
func TaskStatusRows(ctx context.Context, client VaultAPIClient) []VaultAPIRow {
	if client == nil {
		return nil
	}
	rows, err := client.ListFields(ctx, "task", []string{"vault", "path", "title", "status"})
	if err != nil {
		return nil
	}
	return rows
}

// TaskStatusFromCloserText reads the status of the vault task a closer's `📌 Task:`
// link names, off the vault-api task rows.
//
// text is the closer text; rows is the task projection the caller read once
// (TaskStatusRows). Returns "" when there is no link or no row matches — an empty
// row set is a valid "unresolvable" answer, which keeps the record an open gate
// rather than suppressing it.
func TaskStatusFromCloserText(text string, rows []VaultAPIRow) string {
	m := closerTaskLink.FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	// PathUnescape, not QueryUnescape: the value is a URL PATH inside the obsidian
	// link, and QueryUnescape turns a literal `+` into a space where Python's
	// urllib.parse.unquote leaves it alone — a task title with a `+` would resolve
	// to a different file.
	vault, err := url.PathUnescape(m[1])
	if err != nil {
		vault = m[1]
	}
	rel, err := url.PathUnescape(m[2])
	if err != nil {
		rel = m[2]
	}
	// The link is transcript data — any session can write it — so a `..` segment
	// must never address a page outside the vault it names. The Python joins the
	// same value unguarded; this is a deliberate divergence, and it costs nothing
	// because a real `📌 Task:` link is always vault-relative.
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
