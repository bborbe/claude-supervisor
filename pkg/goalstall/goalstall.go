// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package goalstall is the `claude-wrapper goal-stall` helper — the goal
// round's stall detector: it records each round's outcome-measurement digest
// (the open criteria's labels, evidence ratings and quoted values from the
// round's coverage rows) into `~/.claude/state/goal-stall/<slug>.json` and
// triggers when it is unchanged for N rounds or a criterion's probe is invalid.
package goalstall

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Exit codes.
const (
	ExitOK      = 0
	ExitError   = 1
	ExitUsage   = 2
	ExitTrigger = 10
)

// Defaults and environment variables.
const (
	DefaultUnchangedRounds = 3
	DefaultStateDir        = "~/.claude/state/goal-stall"
	StateDirEnv            = "GOAL_STALL_STATE_DIR"
	DefaultStoreURL        = "http://localhost:18080"
	StoreURLEnv            = "ATTENTION_STORE_URL"
)

// Rating is one open criterion's evidence rating.
type Rating string

// Evidence ratings.
const (
	RatingMeasured     Rating = "measured"
	RatingAsserted     Rating = "asserted"
	RatingNone         Rating = "none"
	RatingProbeInvalid Rating = "probe-invalid"
)

// AvailableRatings lists every valid Rating value.
var AvailableRatings = []Rating{RatingMeasured, RatingAsserted, RatingNone, RatingProbeInvalid}

var slugSeparators = regexp.MustCompile(`[^a-z0-9]+`)

// Slug reduces a subject or criterion to a filename-safe token.
func Slug(value string) string {
	return strings.Trim(slugSeparators.ReplaceAllString(strings.ToLower(value), "-"), "-")
}

// slugOrHash is Slug with a hash fallback, so distinct names never share a slug.
func slugOrHash(value string) string {
	if slug := Slug(value); slug != "" {
		return slug
	}
	sum := sha256.Sum256([]byte(value))
	return "x" + hex.EncodeToString(sum[:6])
}

// expandUser resolves a leading `~` against the home directory.
func expandUser(path string) string {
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

// StateDir resolves the stall state directory: flag, then environment, then default.
func StateDir(flag string, lookup func(string) (string, bool)) string {
	if strings.TrimSpace(flag) != "" {
		return expandUser(flag)
	}
	if value, ok := lookup(StateDirEnv); ok && strings.TrimSpace(value) != "" {
		return expandUser(value)
	}
	return expandUser(DefaultStateDir)
}

// StatePath is the state file path for one goal.
func StatePath(dir, subject string) string {
	return filepath.Join(dir, slugOrHash(subject)+".json")
}

// StoreURL resolves the attention store URL: flag, then environment, then default.
func StoreURL(flag string, lookup func(string) (string, bool)) string {
	if strings.TrimSpace(flag) != "" {
		return strings.TrimRight(strings.TrimSpace(flag), "/")
	}
	if value, ok := lookup(StoreURLEnv); ok && strings.TrimSpace(value) != "" {
		return strings.TrimRight(strings.TrimSpace(value), "/")
	}
	return DefaultStoreURL
}
