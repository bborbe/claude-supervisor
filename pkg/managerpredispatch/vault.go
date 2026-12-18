// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const tasksDirname = "25 Tasks"

const unparsedBlocker = "<unparsed blocked_by entry>"

var (
	frontmatterRe = regexp.MustCompile(`(?s)^---\n(.*?)\n---`)
	wikilinkRe    = regexp.MustCompile(`\[\[(.+?)\]\]`)
	goalsListRe   = regexp.MustCompile(`^\s*-\s*\[\[(.+?)\]\]`)
)

func splitFrontmatter(text string) (string, bool) {
	match := frontmatterRe.FindStringSubmatch(text)
	if match == nil {
		return "", false
	}
	return match[1], true
}

func fmScalar(fm, key string) string {
	re := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:\s*(.*)$`)
	match := re.FindStringSubmatch(fm)
	if match == nil {
		return ""
	}
	return strings.TrimSpace(match[1])
}

func unescapeScalar(text string) string {
	return strings.ReplaceAll(text, "''", "'")
}

func fmListBody(fm, key string) *string {
	re := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:(.*)$`)
	match := re.FindStringSubmatch(fm)
	if match == nil {
		return nil
	}
	rest := match[1]
	if trimmed := strings.TrimSpace(rest); trimmed != "" && trimmed != "[]" {
		return &rest
	}
	blockRe := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:\s*\n((?:[ \t]+-.*\n?)*)`)
	block := blockRe.FindStringSubmatch(fm)
	if block == nil {
		return nil
	}
	if block[1] == "" {
		return nil
	}
	return &block[1]
}

func fmWikilinks(fm, key string) []string {
	body := fmListBody(fm, key)
	if body == nil {
		return []string{}
	}
	matches := wikilinkRe.FindAllStringSubmatch(*body, -1)
	out := make([]string, 0, len(matches))
	for _, match := range matches {
		out = append(out, unescapeScalar(match[1]))
	}
	return out
}

func taskIndex(tasksDir string) map[string]string {
	entries, err := os.ReadDir(tasksDir)
	if err != nil {
		return map[string]string{}
	}
	out := map[string]string{}
	for _, entry := range entries {
		out[strings.ToLower(entry.Name())] = entry.Name()
	}
	return out
}

func tasksIndexForWrite(ctx context.Context, tasksDir string, stderr io.Writer) map[string]string {
	entries, err := os.ReadDir(tasksDir)
	if err != nil {
		message := err.Error()
		if pathErr, ok := err.(*os.PathError); ok {
			message = pathErr.Err.Error()
		}
		// Python's OSError.strerror is capitalised ("No such file or directory").
		if message != "" {
			message = strings.ToUpper(message[:1]) + message[1:]
		}
		fmt.Fprintf(stderr, "note: cannot read %s (%s) — every verdict name is stored as sent, unnormalised\n", tasksDir, message)
		return map[string]string{}
	}
	if len(entries) == 0 {
		fmt.Fprintf(stderr, "note: %s is empty — every verdict name is stored as sent, unnormalised\n", tasksDir)
	}
	out := map[string]string{}
	for _, entry := range entries {
		out[strings.ToLower(entry.Name())] = entry.Name()
	}
	return out
}

func pythonBasename(path string) string {
	trimmed := strings.TrimRight(path, "/")
	if trimmed == "" {
		return ""
	}
	if index := strings.LastIndex(trimmed, "/"); index >= 0 {
		return trimmed[index+1:]
	}
	return trimmed
}

func trackedName(raw string) string {
	base := pythonBasename(strings.TrimSpace(raw))
	if strings.HasSuffix(strings.ToLower(base), ".md") {
		base = base[:len(base)-3]
	}
	return strings.TrimSpace(base)
}

func resolveTaskFile(tasksDir, name string, index map[string]string) string {
	if index == nil {
		index = taskIndex(tasksDir)
	}
	entry := index[strings.ToLower(name+".md")]
	if entry != "" {
		return filepath.Join(tasksDir, entry)
	}
	return filepath.Join(tasksDir, name+".md")
}

func cell(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, "\t", " "), "\n", " ")
}

type blockedVerdict struct {
	Entries []string
	Unmet   []string
	Blocked bool
}

func blockedByVerdict(ctx context.Context, fm, tasksDir string, index map[string]string) blockedVerdict {
	entries := fmWikilinks(fm, "blocked_by")
	if len(entries) == 0 && fmListBody(fm, "blocked_by") != nil {
		return blockedVerdict{Entries: []string{}, Unmet: []string{unparsedBlocker}, Blocked: true}
	}
	unmet := []string{}
	for _, name := range entries {
		path := resolveTaskFile(tasksDir, name, index)
		data, err := os.ReadFile(path)
		blockerFM := ""
		if err == nil {
			if fm, ok := splitFrontmatter(string(data)); ok {
				blockerFM = fm
			}
		}
		if fmScalar(blockerFM, "status") != "completed" {
			unmet = append(unmet, name)
		}
	}
	return blockedVerdict{Entries: entries, Unmet: unmet, Blocked: len(unmet) > 0}
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func pageTypeOf(ctx context.Context, path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	fm, ok := splitFrontmatter(string(data))
	if !ok {
		return ""
	}
	return fmScalar(fm, "page_type")
}

func declaredMembers(topicPath string) ([]string, error) {
	data, err := os.ReadFile(topicPath)
	if err != nil {
		return nil, err
	}
	re := regexp.MustCompile(`(?ms)^## Goals\s*\n(.*?)(?:\n## |\n# |\z)`)
	match := re.FindStringSubmatch(string(data))
	if match == nil {
		return nil, &subjectError{message: "no `## Goals` section in " + topicPath}
	}
	members := []string{}
	for _, line := range strings.Split(match[1], "\n") {
		hit := goalsListRe.FindStringSubmatch(line)
		if hit != nil {
			members = append(members, strings.TrimSpace(hit[1]))
		}
	}
	return members, nil
}

// subjectError is the Python ValueError shape resolve_subject raises.
type subjectError struct{ message string }

func (e *subjectError) Error() string { return e.message }

func resolveSubject(ctx context.Context, vault, subject string) (string, []string, error) {
	goalPath := filepath.Join(vault, "24 Goals", subject+".md")
	topicPath := filepath.Join(vault, "23 Topics", subject+".md")
	isGoal := pathExists(goalPath)
	isTopic := pathExists(topicPath) && pageTypeOf(ctx, topicPath) == "topic"
	if isGoal && isTopic {
		return "", nil, &subjectError{message: "ambiguous subject: both " + goalPath + " and " + topicPath + " resolve"}
	}
	if isGoal {
		return "goal", []string{subject}, nil
	}
	if isTopic {
		members, err := declaredMembers(topicPath)
		if err != nil {
			return "", nil, err
		}
		return "topic", members, nil
	}
	return "", nil, &subjectError{
		message: "no subject page for " + pyRepr(subject) + " in 24 Goals/ or 23 Topics/",
	}
}

func vaultRootError(vault string) string {
	if !filepath.IsAbs(vault) {
		return "--vault must be an absolute path: " + pyRepr(vault) +
			" — a relative path (a vault NAME included) resolves against the caller's cwd, " +
			"so the same call gates a different tree depending on where it runs"
	}
	if !isDir(vault) {
		return "--vault is not a directory: " + pyRepr(vault)
	}
	markers := []string{"24 Goals", "23 Topics"}
	for _, marker := range markers {
		if isDir(filepath.Join(vault, marker)) {
			return ""
		}
	}
	return "--vault is not a vault root: " + pyRepr(vault) + " — it holds no " +
		pyRepr(markers[0]) + " or " + pyRepr(markers[1])
}

// sortedStrings returns a sorted copy.
func sortedStrings(values []string) []string {
	out := append([]string(nil), values...)
	sort.Strings(out)
	return out
}
