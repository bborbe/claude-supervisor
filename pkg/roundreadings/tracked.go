// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package roundreadings

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// receiptStateSubdir is the folder's name under this service's own state root.
const receiptStateSubdir = "manager-receipts"

// stateRoot is this service's own state root — deliberately outside `~/.claude/state`,
// which belongs to the claude-wrapper daemon. It honours `XDG_STATE_HOME` exactly as the
// Python side does, so an operator who sets it does not get the daemon reading one
// directory while `scripts/manager-receipt.py` writes another.
func stateRoot() string {
	if base := os.Getenv("XDG_STATE_HOME"); base != "" {
		return filepath.Join(base, "claude-supervisor")
	}
	return filepath.Join(os.Getenv("HOME"), ".local", "state", "claude-supervisor")
}

// slugSeparators matches every run of characters a slug cannot carry. Anything
// outside a-z0-9 — including an accented letter — collapses to one separator.
var slugSeparators = regexp.MustCompile(`[^a-z0-9]+`)

// Slug reduces a subject name to a filename-safe token.
func Slug(topic string) string {
	return strings.Trim(slugSeparators.ReplaceAllString(strings.ToLower(topic), "-"), "-")
}

// ReceiptsDir resolves the receipts directory: the environment, then the default.
// It is NOT the attention state dir `StateDir` resolves — the readings document
// lives under manager-receipts, and conflating the two would write it into the
// event-log directory.
func ReceiptsDir() string {
	if fromEnv := os.Getenv("MANAGER_RECEIPT_STATE_DIR"); fromEnv != "" {
		return expandHome(fromEnv)
	}
	return filepath.Join(stateRoot(), receiptStateSubdir)
}

// expandHome resolves a leading `~/` against the home directory, as the Python's
// `os.path.expanduser` did. Without it an env override of `~/x` stays a literal
// `~`-prefixed path — a silently wrong directory rather than an error, which is the
// failure mode a parity port must not introduce.
func expandHome(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, path[2:])
}

// ReadingsPath is the readings document's path for one subject.
func ReadingsPath(subject string) string {
	return filepath.Join(ReceiptsDir(), Slug(subject)+".readings")
}

// ReadTracked reads the tracked set, one name per line.
//
// A missing file is an empty set, not a crash: the caller treats "nothing tracked"
// as an empty round, and an error there would take the whole reading down for a
// state the operator can create by simply not writing the file.
func ReadTracked(path string) []string {
	body, err := os.ReadFile(path)
	if err != nil {
		return []string{}
	}
	out := make([]string, 0, 8)
	for _, line := range strings.Split(string(body), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// stateRank orders the three probe states. An unknown state ranks as the worst,
// so a typo can never wash out a sibling's real failure.
var stateRank = map[string]int{
	FeedStateRead:    0,
	FeedStatePartial: 1,
	FeedStateUnread:  2,
}

// WorstState returns the worse of the given states.
//
// `read` < `partial` < `unread`: one failed probe is never washed out by a sibling
// that succeeded. Ties keep the FIRST occurrence, and an unknown state ranks worst
// — both match the Python's `max` over a rank map with a default of 2.
func WorstState(states ...string) string {
	worst := ""
	worstRank := -1
	for _, state := range states {
		rank, known := stateRank[state]
		if !known {
			rank = 2
		}
		if rank > worstRank {
			worst, worstRank = state, rank
		}
	}
	return worst
}

// Under reports whether `path` is at or below `root`.
//
// ⚠️ The separator on the prefix is load-bearing: without it `/a/bc` reads as
// "under" `/a/b`, and a session in a sibling vault would be swept into the wrong
// round.
func Under(path, root string) bool {
	root = strings.TrimRight(root, string(os.PathSeparator))
	return path == root || strings.HasPrefix(path, root+string(os.PathSeparator))
}
