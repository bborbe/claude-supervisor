// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bborbe/errors"
)

// WrapperURLRow is one live session's wrapper target, as read from its session
// record.
type WrapperURLRow struct {
	SessionID string
	// Vault is the record's options.vault. Empty on a record written before the
	// field existed.
	Vault string
	Cwd   string
	// WrapperURL is the record's resolved wrapper base URL. Empty on a record
	// written before the field existed — a reader reports that as unknown.
	WrapperURL string
	// Flagged is true when a private-family row carries a target that is not a
	// loopback wrapper on port 18090.
	Flagged bool
}

// IsPrivateFamily reports whether vault names a private-family vault.
func IsPrivateFamily(vault string) bool {
	return strings.HasPrefix(strings.TrimSpace(vault), "private-")
}

// IsLoopbackWrapperOrigin reports whether raw is a loopback wrapper origin on
// port 18090 (`http://127.0.0.1:18090` or `http://localhost:18090`).
func IsLoopbackWrapperOrigin(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil {
		return false
	}
	if u.Scheme != "http" {
		return false
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	if u.Path != "" && u.Path != "/" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return false
	}
	return u.Port() == "18090"
}

// recordAlive reports whether the record's child is still the process holding
// its pid: the pid is alive and its start time matches the record's
// ChildStartedAt (a reused pid belongs to a different process).
func recordAlive(record SessionRecord) bool {
	if !processAlive(record.ChildPID) {
		return false
	}
	current, ok := procStartTime(record.ChildPID)
	return !pidReused(recordedChildStart(record), current, ok)
}

// ScanWrapperURLs reads every session record under roots and returns one row per
// live session (a record whose child_pid is alive). A record written before the
// wrapper_url field existed yields a row with an empty WrapperURL, reported as
// unknown and never flagged.
func ScanWrapperURLs(ctx context.Context, roots []string) ([]WrapperURLRow, error) {
	rows := make([]WrapperURLRow, 0, 64)
	seen := map[string]bool{}
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, errors.Wrapf(ctx, err, "read session root %q failed", root)
		}
		for _, entry := range entries {
			if !entry.IsDir() || seen[entry.Name()] {
				continue
			}
			raw, readErr := os.ReadFile(
				filepath.Join(root, entry.Name(), "record.json"),
			)
			if readErr != nil {
				continue
			}
			var record SessionRecord
			if unmarshalErr := json.Unmarshal(raw, &record); unmarshalErr != nil {
				continue
			}
			seen[entry.Name()] = true
			if !recordAlive(record) {
				continue
			}
			id := record.ID
			if id == "" {
				id = entry.Name()
			}
			row := WrapperURLRow{
				SessionID:  id,
				Vault:      record.Options.Vault,
				Cwd:        record.Cwd,
				WrapperURL: record.WrapperURL,
			}
			row.Flagged = row.WrapperURL != "" &&
				IsPrivateFamily(row.Vault) &&
				!IsLoopbackWrapperOrigin(row.WrapperURL)
			rows = append(rows, row)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].SessionID < rows[j].SessionID })
	return rows, nil
}

// DefaultWrapperURLRoots returns the family session state roots the scan reads:
// the primary root (SessionRoot) and, when it exists, its sibling
// `claude-wrapper-brogrammers/sessions`.
func DefaultWrapperURLRoots(ctx context.Context) ([]string, error) {
	primary, err := SessionRoot(ctx, "", "", nil)
	if err != nil {
		return nil, err
	}
	roots := []string{primary}
	sibling := filepath.Join(filepath.Dir(filepath.Dir(primary)), "claude-wrapper-brogrammers", "sessions")
	if info, statErr := os.Stat(sibling); statErr == nil && info.IsDir() {
		roots = append(roots, sibling)
	}
	return roots, nil
}
