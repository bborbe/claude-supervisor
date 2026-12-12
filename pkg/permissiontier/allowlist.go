// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"regexp"
	"sort"
	"strings"
)

var (
	// shellMeta matches a character the shell rewrites, so a command carrying one is not a
	// whole-token prefix match.
	shellMeta = regexp.MustCompile("[;&|`<>\n(){}*?\\[\\]$'\"\\\\]")
	// nonShellWhitespace matches whitespace other than space and tab.
	nonShellWhitespace = regexp.MustCompile(`[^\S \t]`)
)

// AllowlistEntry is one entry of `server/manager-allowlist.json`.
type AllowlistEntry struct {
	Tool    string  `json:"tool"`
	Prefix  string  `json:"prefix"`
	Exact   bool    `json:"exact"`
	Confine *string `json:"confine"`
}

// Context carries the caller's claim about the environment an allowlist entry confines to.
type Context struct {
	// RunnerConfigClean is the caller's claim that the runner config is unmodified.
	RunnerConfigClean bool
}

// CommandTokens splits a command into whole-token words for allowlist matching, or nil when the
// command cannot be matched safely.
func CommandTokens(cmd string) []string {
	if shellMeta.MatchString(cmd) || nonShellWhitespace.MatchString(cmd) {
		return nil
	}
	tokens := strings.Fields(cmd)
	if len(tokens) == 0 || envPattern.MatchString(tokens[0]) {
		return nil
	}
	return tokens
}

// MatchAllowlist returns the allowlist entry matching a command, or nil.
//
// Matching is a whole-token prefix match; an entry with Exact matches only when the command has
// no further tokens. An entry whose Confine is not satisfied is skipped — an unknown confine is
// one nothing enforces, so it fails closed rather than allowing.
func MatchAllowlist(entries []AllowlistEntry, tool, cmd string, context Context) *AllowlistEntry {
	tokens := CommandTokens(cmd)
	if len(entries) == 0 || tokens == nil {
		return nil
	}
	sorted := make([]AllowlistEntry, len(entries))
	copy(sorted, entries)
	sort.SliceStable(sorted, func(i, j int) bool {
		return len(strings.Fields(sorted[i].Prefix)) > len(strings.Fields(sorted[j].Prefix))
	})
	for i := range sorted {
		entry := &sorted[i]
		if entry.Tool != "*" && entry.Tool != tool {
			continue
		}
		prefix := strings.Fields(entry.Prefix)
		if len(prefix) == 0 || len(prefix) > len(tokens) {
			continue
		}
		if entry.Exact && len(tokens) != len(prefix) {
			continue
		}
		if !equalWords(tokens[:len(prefix)], prefix) {
			continue
		}
		if entry.Confine != nil &&
			(*entry.Confine != "clean-runner-config" || !context.RunnerConfigClean) {
			continue
		}
		return entry
	}
	return nil
}

// equalWords reports whether two token slices are equal.
func equalWords(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}
