// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

// Fixture-backed sweep-gate read seams for tests.
//
// They live in a test file because the production package must carry no
// frontmatter parser: the daemon reads task and goal pages through vault-api
// (pkg/task_source_vaultapi.go and pkg/subject_source_vaultapi.go). These read
// a fixture vault the way vault-api serves it — a real YAML decode feeding
// sweepgate's own map-side builders (TaskFromPage) — so a test compares the
// sweep gate against a vault-api-shaped read, not against a second opinion about
// what a task page is.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	yaml "go.yaml.in/yaml/v3"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

var (
	fixtureGoalsHeaderRe = regexp.MustCompile(`(?m)^## Goals\s*\n`)
	fixtureCheckboxRe    = regexp.MustCompile(`^\s*-\s*\[([ xX/])\]`)
	fixtureWikilinkRe    = regexp.MustCompile(`\[\[(.+?)\]\]`)
	fixturePlainItemRe   = regexp.MustCompile(`^\s*-\s+(.+)$`)
)

// fixtureTaskSource reads a vault's task rows from `25 Tasks/` on disk.
type fixtureTaskSource struct{}

// ListTasks lists the vault's `25 Tasks/` and reads each page.
//
// An unreadable directory is an ERROR: the seam carries one answer, and the
// fail-closed one is what the vault-api source must also produce.
func (fixtureTaskSource) ListTasks(_ context.Context, vault string) ([]sweepgate.Task, error) {
	tasksDir := filepath.Join(vault, "25 Tasks")
	entries, err := os.ReadDir(tasksDir)
	if err != nil {
		return nil, err
	}
	tasks := make([]sweepgate.Task, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		path := filepath.Join(tasksDir, entry.Name())
		task, ok := fixtureTaskFromPath(path)
		if !ok {
			continue
		}
		// The path is the id: a fixture has no index ids, and the path is the one
		// handle that addresses the same page.
		task.ID = path
		tasks = append(tasks, task)
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].Name < tasks[j].Name })
	return tasks, nil
}

// TaskByID reads the page the shallow row's id addresses.
func (fixtureTaskSource) TaskByID(
	_ context.Context,
	_ string,
	shallow sweepgate.Task,
) (sweepgate.Task, bool, error) {
	task, ok := fixtureTaskFromPath(shallow.ID)
	return task, ok, nil
}

// fixtureSubjectSource lists a vault's goal and topic folders.
type fixtureSubjectSource struct{}

// ListSubjects lists the vault's goal or topic folder.
func (fixtureSubjectSource) ListSubjects(_ context.Context, vault, kind string) ([]string, error) {
	folder := "24 Goals"
	if kind == sweepgate.SubjectKindTopic {
		folder = "23 Topics"
	}
	entries, err := os.ReadDir(filepath.Join(vault, folder))
	if err != nil {
		// A vault with no `23 Topics/` folder has no topics; that is an empty
		// list, not a fault. The vault-api source keeps erroring on an unreachable
		// service, because there the answer genuinely is unknown.
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		names = append(names, strings.TrimSuffix(entry.Name(), ".md"))
	}
	return names, nil
}

// Page reads one page from disk into the document shape the index serves.
func (fixtureSubjectSource) Page(
	_ context.Context,
	vault, relPath string,
) (sweepgate.PageDocument, bool, error) {
	raw, err := os.ReadFile(filepath.Join(vault, filepath.FromSlash(relPath)))
	if err != nil {
		if os.IsNotExist(err) {
			return sweepgate.PageDocument{}, false, nil
		}
		return sweepgate.PageDocument{}, false, err
	}
	decoded, body, ok := fixtureSplitPage(string(raw))
	if !ok {
		return sweepgate.PageDocument{
			Body:    string(raw),
			Members: fixtureMembers(string(raw)),
		}, true, nil
	}
	runningRaw, runningSet := decoded["running"]
	return sweepgate.PageDocument{
		Status:           fixtureScalar(decoded["status"]),
		Running:          strings.EqualFold(strings.TrimSpace(fixtureScalar(runningRaw)), "true"),
		RunningSet:       runningSet,
		QuietCheckExempt: fixtureScalar(decoded["quiet_check_exempt"]),
		Body:             body,
		Members:          fixtureMembers(string(raw)),
	}, true, nil
}

// withFixtureSources fills the two index seams with fixture-backed readers.
func withFixtureSources(cfg sweepgate.Config) sweepgate.Config {
	if cfg.Tasks == nil {
		cfg.Tasks = fixtureTaskSource{}
	}
	if cfg.SubjectPages == nil {
		cfg.SubjectPages = fixtureSubjectSource{}
	}
	return cfg
}

// fixtureTaskFromPath builds one task through a real YAML decode and the
// map-side builder the vault-api source uses.
func fixtureTaskFromPath(path string) (sweepgate.Task, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return sweepgate.Task{}, false
	}
	info, err := os.Stat(path)
	if err != nil {
		return sweepgate.Task{}, false
	}
	decoded, body, ok := fixtureSplitPage(string(raw))
	if !ok {
		return sweepgate.Task{}, false
	}
	name := strings.TrimSuffix(filepath.Base(path), ".md")
	return sweepgate.TaskFromPage(name, decoded, body, info.ModTime()), true
}

// fixtureSplitPage returns a page's decoded frontmatter map and its body.
func fixtureSplitPage(raw string) (map[string]any, string, bool) {
	rest, ok := strings.CutPrefix(raw, "---\n")
	if !ok {
		return nil, "", false
	}
	var block, body string
	if strings.HasPrefix(rest, "---") {
		body = strings.TrimPrefix(strings.TrimPrefix(rest[3:], "\r"), "\n")
	} else {
		idx := strings.Index(rest, "\n---")
		if idx < 0 {
			return nil, "", false
		}
		block = rest[:idx]
		body = strings.TrimPrefix(strings.TrimPrefix(rest[idx+4:], "\r"), "\n")
	}
	decoded := map[string]any{}
	if strings.TrimSpace(block) != "" {
		if err := yaml.Unmarshal([]byte(block), &decoded); err != nil {
			return nil, "", false
		}
	}
	return decoded, body, true
}

// fixtureScalar renders one decoded YAML value as text.
func fixtureScalar(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case time.Time:
		return typed.Format(time.RFC3339)
	default:
		return fmt.Sprint(typed)
	}
}

// fixtureMembers parses a `## Goals` section the way the index does: a wikilink
// bullet, a plain-scalar bullet, and a nested item all declare members; a
// struck-through wikilink and a checkbox line do not.
func fixtureMembers(raw string) []string {
	loc := fixtureGoalsHeaderRe.FindStringIndex(raw)
	if loc == nil {
		return []string{}
	}
	section := raw[loc[1]:]
	for _, terminator := range []string{"\n## ", "\n# "} {
		if idx := strings.Index(section, terminator); idx >= 0 {
			section = section[:idx]
		}
	}
	members := make([]string, 0)
	for _, line := range strings.Split(section, "\n") {
		if fixtureCheckboxRe.MatchString(line) {
			continue
		}
		hit := fixturePlainItemRe.FindStringSubmatch(line)
		if hit == nil {
			continue
		}
		text := strings.TrimSpace(hit[1])
		if strings.HasPrefix(text, "~~") {
			continue
		}
		if link := fixtureWikilinkRe.FindStringSubmatch(text); link != nil {
			members = append(members, strings.TrimSpace(link[1]))
			continue
		}
		if idx := strings.Index(text, " — "); idx >= 0 {
			text = text[:idx]
		}
		members = append(members, strings.TrimSpace(text))
	}
	return members
}
