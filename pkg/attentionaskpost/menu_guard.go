// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/text/cases"
)

// topicSubdirs and goalSubdirs are the Python's `TOPIC_SUBDIRS` / `GOAL_SUBDIRS`.
var (
	topicSubdirs = []string{"23 Topics"}
	goalSubdirs  = []string{"24 Goals", "23 Goals"}
)

// RegistryEntry is the registry record for sessionID, or nil.
//
// ⚠️ `nil` is the fail-open answer, not an error. An unreadable directory, an
// unparsable entry and a session absent from the registry all mean "not proven to
// be a manager", and the guard allows what it cannot prove.
func RegistryEntry(sessionID, directory string) map[string]any {
	if sessionID == "" {
		return nil
	}
	if directory == "" {
		directory = sessionsDir()
	}
	paths, err := filepath.Glob(filepath.Join(directory, "*.json"))
	if err != nil {
		return nil
	}
	sort.Strings(paths)
	for _, path := range paths {
		body, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal(body, &entry); err != nil {
			continue
		}
		if id, _ := entry["sessionId"].(string); id == sessionID {
			return entry
		}
	}
	return nil
}

// sessionsDir is the Python's `sessions_dir()` — the session registry's directory,
// read at call time so a test can point it elsewhere.
func sessionsDir() string {
	if value := os.Getenv("CLAUDE_SESSIONS_DIR"); value != "" {
		return expandHome(value)
	}
	return expandHome("~/.claude/sessions")
}

// VaultPageNames returns (topics, goals): lowercased page title -> title, over every
// vault.
//
// A missing Obsidian root degrades to two empty maps rather than aborting: the caller
// reads that as an unresolvable vault and fails open. Only directory listings are
// read — never a page body.
func VaultPageNames() (map[string]string, map[string]string) {
	topics := map[string]string{}
	goals := map[string]string{}
	root := expandHome(envOr("OBSIDIAN_DIR", "~/Documents/Obsidian"))
	entries, err := os.ReadDir(root)
	if err != nil {
		return topics, goals
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		vault := filepath.Join(root, name)
		info, err := os.Stat(vault)
		if err != nil || !info.IsDir() {
			continue
		}
		for _, group := range []struct {
			subdirs []string
			out     map[string]string
		}{
			{topicSubdirs, topics},
			{goalSubdirs, goals},
		} {
			for _, sub := range group.subdirs {
				dir := filepath.Join(vault, sub)
				din, err := os.Stat(dir)
				if err != nil || !din.IsDir() {
					continue
				}
				pages, err := filepath.Glob(filepath.Join(dir, "*.md"))
				if err != nil {
					continue
				}
				for _, page := range pages {
					base := filepath.Base(page)
					title := strings.TrimSuffix(base, ".md")
					group.out[cases.Fold().String(title)] = title
				}
			}
		}
	}
	return topics, goals
}
