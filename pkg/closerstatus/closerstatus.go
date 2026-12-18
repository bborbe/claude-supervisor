// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package closerstatus resolves the status of the vault task a closer's
// `📌 Task:` link names, off the vault-api task projection.
//
// It is a leaf package so both `pkg` and `pkg/wnmsurface` can read the same rule
// without an import cycle (`pkg` reaches `wnmsurface` through `pkg/sweepgate`).
package closerstatus

import (
	"context"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/golang/glog"
)

// Fields is the task projection the closer lookup reads.
var Fields = []string{"vault", "path", "title", "status"}

// Row is one task row of the vault-api list projection.
type Row struct {
	Vault  string
	Path   string
	Title  string
	Status string
}

// Fetcher reads the vault-api task rows narrowed to fields.
type Fetcher func(ctx context.Context, fields []string) ([]Row, error)

// closerTaskLink captures the vault name and the vault-relative task path from a
// closer's `📌 Task:` link.
var closerTaskLink = regexp.MustCompile(`📌 Task: \[[^\]]*\]\(obsidian://open\?vault=([^&]+)&file=([^)]+)\)`)

// HasTaskLink reports whether text carries a closer's `📌 Task:` link.
func HasTaskLink(text string) bool {
	return closerTaskLink.MatchString(text)
}

// LoggedRows reads the task projection through fetch and emits one audit log line
// per boundary call — the failure branch or the success branch, never both.
//
// A read error answers nil rows: every link then resolves to "", which keeps the
// record an open gate rather than suppressing it — the fail-closed answer a
// missing page gave before the conversion.
func LoggedRows(ctx context.Context, fetch Fetcher) []Row {
	if fetch == nil {
		return nil
	}
	start := time.Now()
	rows, err := fetch(ctx, Fields)
	if err != nil {
		glog.Warningf(
			"vault-api list task rows fields=%s rows=0 elapsed_ms=%d err=%v",
			strings.Join(Fields, ","),
			time.Since(start).Milliseconds(),
			err,
		)
		return nil
	}
	glog.Infof(
		"vault-api list task rows fields=%s rows=%d elapsed_ms=%d",
		strings.Join(Fields, ","),
		len(rows),
		time.Since(start).Milliseconds(),
	)
	return rows
}

// StatusFromText returns the status of the vault task a closer's `📌 Task:` link
// names, matched off the rows by vault and full vault-relative path (title
// fallback only when the projection omitted the path).
//
// Returns "" when there is no link or no row matches — an empty row set is a valid
// "unresolvable" answer, which keeps the record an open gate rather than
// suppressing it.
func StatusFromText(text string, rows []Row) string {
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
	want := strings.TrimSuffix(
		strings.TrimPrefix(filepath.ToSlash(rel), "/"), ".md")
	want = filepath.ToSlash(filepath.Clean(want))
	base := want
	if idx := strings.LastIndex(want, "/"); idx >= 0 {
		base = want[idx+1:]
	}
	if want == "" || want == "." || base == "" {
		return ""
	}
	for _, row := range rows {
		if row.Vault != "" && vault != "" && row.Vault != vault {
			continue
		}
		// Match the full vault-relative path when the row carries one, so a
		// duplicate basename in another folder cannot answer with the wrong
		// task's status; fall back to the title only when the projection
		// omitted the path.
		if row.Path != "" {
			rowPath := strings.TrimSuffix(
				strings.TrimPrefix(filepath.ToSlash(row.Path), "/"), ".md")
			if rowPath == want {
				return row.Status
			}
			continue
		}
		if row.Title == base {
			return row.Status
		}
	}
	return ""
}
