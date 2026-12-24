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
	"sync"

	"github.com/golang/glog"

	"github.com/bborbe/claude-supervisor/pkg"
)

const tasksDirname = "25 Tasks"

const unparsedBlocker = "<unparsed blocked_by entry>"

var (
	frontmatterRe = regexp.MustCompile(`(?s)^---\n(.*?)\n---`)
	wikilinkRe    = regexp.MustCompile(`\[\[(.+?)\]\]`)
)

func splitFrontmatter(text string) (string, bool) {
	match := frontmatterRe.FindStringSubmatch(text)
	if match == nil {
		return "", false
	}
	return match[1], true
}

// fmScalar returns the value of `key:` in a frontmatter block — the same answer
// as the regex `(?m)^key:\s*(.*)$` followed by TrimSpace, scanned directly.
//
// It used to compile that regex on every call; the gate's per-file pass calls it
// three times per approved row (16,786 rows), and compiling + running the regex
// was 32% of the `manager-predispatch --api` CPU in the trace (measured
// 2026-12-21). The scan keeps the regex's exact semantics: the key must start a
// line, `\s*` skips whitespace including newlines, and the value runs to the end
// of that line.
func fmScalar(fm, key string) string {
	prefix := key + ":"
	for i := 0; i < len(fm); i++ {
		if i != 0 && fm[i-1] != '\n' {
			continue
		}
		if !strings.HasPrefix(fm[i:], prefix) {
			continue
		}
		j := i + len(prefix)
		for j < len(fm) && isFrontmatterSpace(fm[j]) {
			j++
		}
		k := j
		for k < len(fm) && fm[k] != '\n' {
			k++
		}
		return strings.TrimSpace(fm[j:k])
	}
	return ""
}

// isFrontmatterSpace reports whether b is a regexp `\s` byte: [\t\n\f\r ].
func isFrontmatterSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\f' || b == '\r'
}

func unescapeScalar(text string) string {
	return strings.ReplaceAll(text, "''", "'")
}

func fmListBody(fm, key string) *string {
	re := cachedRegexp(`(?m)^` + regexp.QuoteMeta(key) + `:(.*)$`)
	match := re.FindStringSubmatch(fm)
	if match == nil {
		return nil
	}
	rest := match[1]
	if trimmed := strings.TrimSpace(rest); trimmed != "" && trimmed != "[]" {
		return &rest
	}
	blockRe := cachedRegexp(`(?m)^` + regexp.QuoteMeta(key) + `:\s*\n((?:[ \t]+-.*\n?)*)`)
	block := blockRe.FindStringSubmatch(fm)
	if block == nil {
		return nil
	}
	if block[1] == "" {
		return nil
	}
	return &block[1]
}

// regexpCacheMax bounds the keyed regexp cache. Keys are frontmatter keys, of
// which a vault carries a handful; beyond the bound a new key compiles per call
// rather than growing the map without limit.
const regexpCacheMax = 64

var (
	regexpCacheMu sync.Mutex
	regexpCache   = map[string]*regexp.Regexp{}
)

// cachedRegexp compiles pattern once and reuses it — fmListBody built two
// regexps per call before.
func cachedRegexp(pattern string) *regexp.Regexp {
	regexpCacheMu.Lock()
	defer regexpCacheMu.Unlock()
	if re, ok := regexpCache[pattern]; ok {
		return re
	}
	re := regexp.MustCompile(pattern)
	if len(regexpCache) < regexpCacheMax {
		regexpCache[pattern] = re
	}
	return re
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
	out := map[string]string{}
	for _, entry := range pkg.TaskPageEntries(tasksDir) {
		key := strings.ToLower(entry.Base)
		if _, exists := out[key]; exists {
			continue
		}
		out[key] = entry.RelPath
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
	for _, entry := range pkg.TaskPageEntries(tasksDir) {
		key := strings.ToLower(entry.Base)
		if _, exists := out[key]; exists {
			continue
		}
		out[key] = entry.RelPath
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

func blockedByVerdict(ctx context.Context, fm, tasksDir string) blockedVerdict {
	entries := fmWikilinks(fm, "blocked_by")
	if len(entries) == 0 && fmListBody(fm, "blocked_by") != nil {
		return blockedVerdict{Entries: []string{}, Unmet: []string{unparsedBlocker}, Blocked: true}
	}
	vaultName := vaultNameOf(filepath.Dir(filepath.Clean(tasksDir)))
	rows, err := vaultAPIClient().ListVault(ctx, "task", vaultName)
	if err != nil {
		// Fail closed: the Python client reads a missing `blocked` field as
		// not-blocked, so an outage must never answer that shape. Every declared
		// blocker is reported unmet, which keeps the row blocked.
		glog.Warningf(
			"blocked_by_verdict: list vault %q: %v — treating every blocker as unmet", vaultName, err,
		)
		return blockedVerdict{Entries: entries, Unmet: entries, Blocked: len(entries) > 0}
	}
	byName := taskRowsByName(rows)
	unmet := []string{}
	for _, name := range entries {
		status := ""
		if blocker, ok := byName[strings.ToLower(name+".md")]; ok {
			status = blocker.Status
		} else if blocker, ok := byName[strings.ToLower(name)]; ok {
			status = blocker.Status
		}
		if status != "completed" {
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

// subjectError is the Python ValueError shape resolve_subject raises.
type subjectError struct{ message string }

func (e *subjectError) Error() string { return e.message }

func resolveSubject(ctx context.Context, vault, subject string) (string, []string, error) {
	return resolveSubjectFromRows(ctx, vaultAPIClient(), vault, vaultNameOf(vault), subject)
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
