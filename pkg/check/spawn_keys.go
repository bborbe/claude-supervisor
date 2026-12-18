// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// spawnKeysExpectedAxisKeys is the seven axes x two thresholds. Raised deliberately when the
// wrapper gains an axis -- never quietly re-derived.
const spawnKeysExpectedAxisKeys = 14

// spawnKeysServerMode is the file whose KNOWN_SPAWN_KEYS list is compared.
const spawnKeysServerMode = "server/spawn-mode.mjs"

// spawnKeysNonAxis are keys that are not cap axes, so they live in neither Go table.
var spawnKeysNonAxis = []string{"mode", "maxStartsPerMinute"}

var (
	spawnKeysPair   = regexp.MustCompile(`\{"([A-Za-z0-9]+)",\s*"([A-Za-z0-9]+)"\}`)
	spawnKeysTag    = regexp.MustCompile(`json:"([A-Za-z0-9]+)"`)
	spawnKeysJSList = regexp.MustCompile(`(?s)const KNOWN_SPAWN_KEYS = \[(.*?)\]`)
	spawnKeysJSStr  = regexp.MustCompile(`'([^']+)'`)
)

// spawnKeysWrapperRoot finds the claude-wrapper checkout, or reports none.
// Deterministic on purpose: $CLAUDE_WRAPPER_SRC, else the repo root, else the main
// checkout, else a sibling. A glob over claude-wrapper-* siblings is wrong -- it would
// silently measure whichever sorted first.
func spawnKeysWrapperRoot(root string) (string, bool) {
	candidates := make([]string, 0, 4)
	if v := os.Getenv("CLAUDE_WRAPPER_SRC"); v != "" {
		candidates = append(candidates, v)
	}
	candidates = append(candidates, root)
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, "Documents", "workspaces", "claude-wrapper"))
	}
	candidates = append(candidates, filepath.Join(filepath.Dir(root), "claude-wrapper"))
	for _, c := range candidates {
		if info, err := os.Stat(filepath.Join(c, "pkg", "spawn_axes.go")); err == nil && !info.IsDir() {
			return c, true
		}
	}
	return "", false
}

// spawnKeysDescribe is the checkout's branch and short revision, so a green run says WHAT
// it measured.
func spawnKeysDescribe(root string) string {
	head, headErr := spawnKeysGit(root, "rev-parse", "--abbrev-ref", "HEAD")
	sha, shaErr := spawnKeysGit(root, "rev-parse", "--short", "HEAD")
	if headErr != nil || shaErr != nil {
		return fmt.Sprintf("%s (revision unknown)", root)
	}
	if head == "" {
		head = "?"
	}
	if sha == "" {
		sha = "?"
	}
	return fmt.Sprintf("%s @ %s %s", root, head, sha)
}

// spawnKeysGit runs one git command in root and returns its trimmed stdout. A non-zero exit
// still yields its stdout; only a failure to run or a timeout is an error.
func spawnKeysGit(root string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		if _, ok := err.(*exec.ExitError); !ok {
			return "", err
		}
	}
	return strings.TrimSpace(string(out)), nil
}

// spawnKeysBlock returns the source from marker to the first closing brace at column zero.
func spawnKeysBlock(text, marker string) (string, bool) {
	start := strings.Index(text, marker)
	if start < 0 {
		return "", false
	}
	end := strings.Index(text[start:], "\n}")
	if end < 0 {
		return text[start:], true
	}
	return text[start : start+end], true
}

// spawnKeysPyList renders a list the way Python's repr does, because the failure messages
// carry it.
func spawnKeysPyList(items []string) string {
	quoted := make([]string, len(items))
	for i, s := range items {
		quoted[i] = "'" + s + "'"
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// spawnKeysSorted returns the sorted keys of a set.
func spawnKeysSorted(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// spawnKeysDerived derives the expected key set from the Go source: axisKeys, the
// pre-rename spellings, and the struct tags that actually parse them.
func spawnKeysDerived(root string) (axis, legacy map[string]bool, fail string) {
	axesSrc, err := os.ReadFile(filepath.Join(root, "pkg", "spawn_axes.go"))
	if err != nil {
		return nil, nil, fmt.Sprintf("  spawn-keys FAIL: pkg/spawn_axes.go cannot be read: %v", err)
	}
	limitsSrc, err := os.ReadFile(filepath.Join(root, "pkg", "spawn_limits.go"))
	if err != nil {
		return nil, nil, fmt.Sprintf("  spawn-keys FAIL: pkg/spawn_limits.go cannot be read: %v", err)
	}

	axesBlock, ok := spawnKeysBlock(string(axesSrc), "var axisKeys")
	if !ok {
		return nil, nil, "  spawn-keys FAIL: pkg/spawn_axes.go has no `var axisKeys` block"
	}
	renamedBlock, ok := spawnKeysBlock(string(limitsSrc), "var renamedSpawnKeys")
	if !ok {
		return nil, nil, "  spawn-keys FAIL: pkg/spawn_limits.go has no `var renamedSpawnKeys` block"
	}

	axis = map[string]bool{}
	for _, m := range spawnKeysPair.FindAllStringSubmatch(axesBlock, -1) {
		axis[m[1]] = true
		axis[m[2]] = true
	}
	if len(axis)%2 != 0 {
		return nil, nil, fmt.Sprintf(
			"  spawn-keys FAIL: pkg/spawn_axes.go yielded %d axis keys, which is odd — "+
				"every axis contributes exactly two (soft and hard), so the parse no longer matches the "+
				"source. Found: %s", len(axis), spawnKeysPyList(spawnKeysSorted(axis)))
	}
	if len(axis) < spawnKeysExpectedAxisKeys {
		return nil, nil, fmt.Sprintf(
			"  spawn-keys FAIL: pkg/spawn_axes.go yielded %d axis keys, expected "+
				"%d — the parse no longer matches the source and has silently missed "+
				"keys. Found: %s", len(axis), spawnKeysExpectedAxisKeys, spawnKeysPyList(spawnKeysSorted(axis)))
	}
	if len(axis) > spawnKeysExpectedAxisKeys {
		return nil, nil, fmt.Sprintf(
			"  spawn-keys FAIL: pkg/spawn_axes.go yielded %d axis keys, more than the "+
				"%d this check knows about. If the wrapper genuinely gained an axis, "+
				"raise EXPECTED_AXIS_KEYS and add the new keys to KNOWN_SPAWN_KEYS; otherwise the parse "+
				"is over-matching. Found: %s", len(axis), spawnKeysExpectedAxisKeys, spawnKeysPyList(spawnKeysSorted(axis)))
	}

	legacy = map[string]bool{}
	for _, m := range spawnKeysPair.FindAllStringSubmatch(renamedBlock, -1) {
		legacy[m[2]] = true
	}
	if len(legacy) == 0 {
		return nil, nil, "  spawn-keys FAIL: pkg/spawn_limits.go yielded no legacy keys"
	}

	structBlock, ok := spawnKeysBlock(string(limitsSrc), "type SpawnConfigFile struct")
	if !ok {
		return nil, nil, "  spawn-keys FAIL: pkg/spawn_limits.go has no `type SpawnConfigFile struct`"
	}
	tags := map[string]bool{}
	for _, m := range spawnKeysTag.FindAllStringSubmatch(structBlock, -1) {
		tags[m[1]] = true
	}
	missingFromStruct := map[string]bool{}
	for k := range axis {
		if !tags[k] {
			missingFromStruct[k] = true
		}
	}
	for k := range legacy {
		if !tags[k] {
			missingFromStruct[k] = true
		}
	}
	if len(missingFromStruct) > 0 {
		return nil, nil, fmt.Sprintf(
			"  spawn-keys FAIL: pkg/spawn_limits.go declares no json tag for %s — "+
				"the wrapper would not parse those keys", spawnKeysPyList(spawnKeysSorted(missingFromStruct)))
	}

	if strings.Count(string(limitsSrc), "applyLegacySpawnKeys(") < 2 {
		return nil, nil, "  spawn-keys FAIL: pkg/spawn_limits.go defines applyLegacySpawnKeys but never calls it"
	}

	return axis, legacy, ""
}

// spawnKeysJSKeys reads the KNOWN_SPAWN_KEYS list from server/spawn-mode.mjs.
func spawnKeysJSKeys(path string) ([]string, string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Sprintf("  spawn-keys FAIL: server/spawn-mode.mjs cannot be read: %v", err)
	}
	match := spawnKeysJSList.FindStringSubmatch(string(data))
	if match == nil {
		return nil, "  spawn-keys FAIL: server/spawn-mode.mjs has no `const KNOWN_SPAWN_KEYS = [`"
	}
	out := []string{}
	for _, m := range spawnKeysJSStr.FindAllStringSubmatch(match[1], -1) {
		out = append(out, m[1])
	}
	return out, ""
}

// runSpawnKeys ports scripts/check-spawn-keys.py: KNOWN_SPAWN_KEYS in server/spawn-mode.mjs
// must equal the key set the Go wrapper actually reads.
func runSpawnKeys(root string, args []string, stdout, stderr io.Writer) int {
	wrapper, ok := spawnKeysWrapperRoot(root)
	if !ok {
		fmt.Fprintln(stderr,
			"  spawn-keys SKIP: no claude-wrapper checkout (set CLAUDE_WRAPPER_SRC to enable). "+
				"CI has none, so the two lists are not compared here.")
		return 0
	}

	axisKeys, legacyKeys, fail := spawnKeysDerived(wrapper)
	if fail != "" {
		// Name WHAT was measured: a main checkout still on master has no
		// renamedSpawnKeys yet, and a bare "no such block" reads as a parse bug rather
		// than "the wrapper change is not on this branch".
		fmt.Fprintf(stderr,
			"%s\n  spawn-keys: measured %s. During a coordinated two-repo "+
				"change set CLAUDE_WRAPPER_SRC to the wrapper's feature worktree.\n",
			fail, spawnKeysDescribe(wrapper))
		return 1
	}

	expected := map[string]bool{}
	for k := range axisKeys {
		expected[k] = true
	}
	for k := range legacyKeys {
		expected[k] = true
	}
	for _, k := range spawnKeysNonAxis {
		expected[k] = true
	}

	actual, fail := spawnKeysJSKeys(filepath.Join(root, spawnKeysServerMode))
	if fail != "" {
		fmt.Fprintln(stderr, fail)
		return 1
	}

	seen := map[string]int{}
	for _, k := range actual {
		seen[k]++
	}
	duplicates := map[string]bool{}
	actualSet := map[string]bool{}
	for _, k := range actual {
		actualSet[k] = true
		if seen[k] > 1 {
			duplicates[k] = true
		}
	}
	missing := map[string]bool{}
	for k := range expected {
		if !actualSet[k] {
			missing[k] = true
		}
	}
	extra := map[string]bool{}
	for k := range actualSet {
		if !expected[k] {
			extra[k] = true
		}
	}

	failures := []string{}
	if len(duplicates) > 0 {
		failures = append(failures, fmt.Sprintf(
			"server/spawn-mode.mjs lists these keys more than once: %s",
			spawnKeysPyList(spawnKeysSorted(duplicates))))
	}
	if len(missing) > 0 {
		failures = append(failures, fmt.Sprintf(
			"server/spawn-mode.mjs is missing keys the wrapper reads: %s — a config using one "+
				"would be told it is ignored", spawnKeysPyList(spawnKeysSorted(missing))))
	}
	if len(extra) > 0 {
		failures = append(failures, fmt.Sprintf(
			"server/spawn-mode.mjs lists keys the wrapper does not read: %s — an operator would "+
				"never be warned about a real typo", spawnKeysPyList(spawnKeysSorted(extra))))
	}

	if len(failures) > 0 {
		for _, f := range failures {
			fmt.Fprintf(stderr, "  spawn-keys FAIL: %s\n", f)
		}
		return 1
	}

	fmt.Fprintf(stdout,
		"  spawn-keys ok: %d keys — %d axis, %d pre-rename, %d non-axis — derived from %s\n",
		len(expected), len(axisKeys), len(legacyKeys), len(spawnKeysNonAxis), spawnKeysDescribe(wrapper))
	return 0
}
