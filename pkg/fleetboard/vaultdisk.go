// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/ownership"
)

const (
	topicSubdir = "23 Topics"
	taskHead    = 2048
)

var (
	goalSubdirs = []string{"24 Goals", "23 Goals"}
	taskSubdirs = []string{"25 Tasks", "24 Tasks", "tasks"}
)

// VaultIndexFromDisk reads every vault once: topic titles, goal titles, the task
// titles, and the two link maps. `roots` scopes the read; nil keeps the fleet-wide
// behaviour. A missing `~/Documents/Obsidian` degrades to an empty index rather than
// aborting the board — a flat board beats no board.
func VaultIndexFromDisk(roots []string) *VaultIndex {
	return vaultIndexFromDisk(nil, roots)
}

// VaultIndexFromDiskContext is VaultIndexFromDisk with cooperative cancellation:
// the ctx is checked between vaults and pages, and a cancelled walk returns nil
// rather than a partial index a caller could mistake for a complete one.
func VaultIndexFromDiskContext(ctx context.Context, roots []string) *VaultIndex {
	if ctx == nil {
		return vaultIndexFromDisk(nil, roots)
	}
	return vaultIndexFromDisk(ctx.Err, roots)
}

// vaultIndexFromDisk is the shared walk; cancelled nil means no cancellation.
func vaultIndexFromDisk(cancelled func() error, roots []string) *VaultIndex {
	isCancelled := func() bool { return cancelled != nil && cancelled() != nil }
	if roots == nil {
		roots = vaultRoots()
	}
	var topics, goals, taskTitles []string
	taskPaths := map[string][]string{}
	var topicPages []string

	for _, vault := range roots {
		if isCancelled() {
			return nil
		}
		for _, p := range pages(vault, []string{topicSubdir}) {
			if isCancelled() {
				return nil
			}
			topics = append(topics, pageTitle(p))
			topicPages = append(topicPages, p)
		}
		for _, p := range pages(vault, goalSubdirs) {
			if isCancelled() {
				return nil
			}
			goals = append(goals, pageTitle(p))
		}
		for _, p := range pages(vault, taskSubdirs) {
			if isCancelled() {
				return nil
			}
			title := pageTitle(p)
			taskTitles = append(taskTitles, title)
			key := strings.ToLower(title)
			taskPaths[key] = append(taskPaths[key], p)
		}
	}

	goalSet := lowerSet(goals)
	taskSet := lowerSet(taskTitles)
	goalTopics := map[string][]string{}
	taskTopics := map[string][]string{}
	for _, p := range topicPages {
		if isCancelled() {
			return nil
		}
		topic := pageTitle(p)
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for _, link := range goalsSectionLinks(string(data)) {
			key := strings.ToLower(strings.TrimSpace(link))
			switch {
			case goalSet[key]:
				goalTopics[key] = appendUnique(goalTopics[key], topic)
			case taskSet[key]:
				taskTopics[key] = appendUnique(taskTopics[key], topic)
			}
		}
	}

	return NewVaultIndex(VaultIndexInput{
		Topics:     topics,
		Goals:      goals,
		TaskTitles: taskTitles,
		GoalTopics: goalTopics,
		TaskTopics: taskTopics,
		LoadTask: func(key string) ([]string, string) {
			return loadTask(key, taskPaths)
		},
	})
}

// loadTask replays every same-titled path in walk order, so a later file with links
// overrides an earlier one — the same rule the eager read applied.
func loadTask(key string, taskPaths map[string][]string) (goals []string, managedBy string) {
	for _, path := range taskPaths[key] {
		block := Frontmatter(readTaskHead(path))
		if links := FrontmatterLinks(block, "goals"); len(links) > 0 {
			goals = trimAll(links)
		}
		if owner := FrontmatterLinks(block, "managed_by"); len(owner) > 0 {
			managedBy = strings.TrimSpace(owner[0])
		}
	}
	return goals, managedBy
}

func trimAll(links []string) []string {
	out := make([]string, len(links))
	for i, l := range links {
		out[i] = strings.TrimSpace(l)
	}
	return out
}

func goalsSectionLinks(text string) []string {
	var out []string
	for _, line := range ownership.GoalsSection(text) {
		if !listItem.MatchString(line) {
			continue
		}
		if m := wikilink.FindStringSubmatch(line); m != nil {
			out = append(out, m[1])
		}
	}
	return out
}

func pages(vault string, subdirs []string) []string {
	var out []string
	for _, sub := range subdirs {
		matches, _ := filepath.Glob(filepath.Join(vault, sub, "*.md"))
		sort.Strings(matches)
		out = append(out, matches...)
	}
	return out
}

func pageTitle(path string) string {
	return strings.TrimSuffix(filepath.Base(path), ".md")
}

func lowerSet(titles []string) map[string]bool {
	out := make(map[string]bool, len(titles))
	for _, t := range titles {
		out[strings.ToLower(t)] = true
	}
	return out
}

func appendUnique(list []string, want string) []string {
	for _, s := range list {
		if s == want {
			return list
		}
	}
	return append(list, want)
}

// readTaskHead reads a task page's frontmatter-bearing head, widening to the full
// file when the block does not close inside the cap — `metrics_sessions` grows per
// resume, and a task that outgrows the cap would lose its whole frontmatter.
func readTaskHead(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	buf := make([]byte, taskHead)
	n, _ := f.Read(buf)
	head := string(buf[:n])
	if strings.HasPrefix(head, "---") && !strings.Contains(head[3:], "\n---") {
		rest, _ := io.ReadAll(f)
		head += string(rest)
	}
	return head
}

// vaultRoots returns every vault directory under OBSIDIAN_DIR.
func vaultRoots() []string {
	root := os.Getenv("OBSIDIAN_DIR")
	if root == "" {
		root = "~/Documents/Obsidian"
	}
	root = expandHome(root)
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, filepath.Join(root, e.Name()))
		}
	}
	return out
}

func expandHome(path string) string {
	if !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, path[2:])
}
