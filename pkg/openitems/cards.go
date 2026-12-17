// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package openitems

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpoll"
)

const (
	// cardDedupPrefix is the stable per-entry dedup key prefix.
	cardDedupPrefix = "open-items:"
	// minCardOptions is the fewest options a card may carry.
	minCardOptions = 2
)

// listMarkerRE is a leading run of list/quote/checkbox/ordinal markers.
var listMarkerRE = regexp.MustCompile(`^(?:\s|[-*+>–—]|\[[ xX]\]|\d+[.)])+`)

// tickSummaryRE matches a manager-loop tick summary.
var tickSummaryRE = regexp.MustCompile(`^Manager-loop tick \d+ \(\d{4}-\d{2}-\d{2}`)

// tickSummaryText strips leading whitespace and list markers before the tick guard.
func tickSummaryText(text string) string {
	text = strings.TrimLeftFunc(text, unicode.IsSpace)
	return listMarkerRE.ReplaceAllString(text, "")
}

// age renders how long ago created_at was, or "?" when unparseable.
func age(createdAt any) string {
	text, ok := createdAt.(string)
	if !ok {
		return "?"
	}
	started, err := time.Parse("2006-01-02T15:04:05Z", text)
	if err != nil {
		return "?"
	}
	seconds := int(time.Since(started).Seconds())
	if seconds < 0 {
		seconds = 0
	}
	if seconds < 3600 {
		return fmt.Sprintf("%dm", seconds/60)
	}
	if seconds < 86400 {
		return fmt.Sprintf("%dh", seconds/3600)
	}
	return fmt.Sprintf("%dd", seconds/86400)
}

// markerFor is the marker rendered on an OPEN entry's summary line, or "".
func markerFor(item *ordered, state TaskState) string {
	if strOf(item.Get("state")) != "open" {
		return ""
	}
	if strOf(item.Get("kind")) == "asked-of-you" {
		return ""
	}
	switch state {
	case StateUnresolvable:
		return " · ⚠️ UNRESOLVABLE"
	case StateUnknown:
		return " · ⚠️ UNCHECKED (no task dirs)"
	case StateNone:
		return " · ⚠️ NO TASK"
	}
	return ""
}

// detailSuffix is the task-state suffix on the detail line.
func detailSuffix(state TaskState) string {
	switch state {
	case StateOK:
		return ""
	case StateUnknown:
		return " (not searched)"
	}
	return " (no file)"
}

// currentPane is $WEZTERM_PANE, or nil outside WezTerm.
func currentPane() any {
	pane := os.Getenv("WEZTERM_PANE")
	if pane == "" {
		return nil
	}
	return pane
}

// attentionAskScript resolves the sibling poster.
func attentionAskScript() string {
	if root := strings.TrimSpace(os.Getenv("CLAUDE_PLUGIN_ROOT")); root != "" {
		return filepath.Join(root, "scripts", "attention-ask.py")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join("scripts", "attention-ask.py")
	}
	return filepath.Join(home, ".claude", "plugins", "marketplaces", "claude-supervisor",
		"scripts", "attention-ask.py")
}

// askTimeout is OPEN_ITEMS_ASK_TIMEOUT, default 30 seconds.
func askTimeout() time.Duration {
	raw := os.Getenv("OPEN_ITEMS_ASK_TIMEOUT")
	if raw == "" {
		return 30 * time.Second
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || value <= 0 {
		return 30 * time.Second
	}
	return time.Duration(value * float64(time.Second))
}

// postCard posts this entry's ask as a board card and returns its item id, or nil.
func postCard(ctx context.Context, item *ordered, sid string, errOut io.Writer) *string {
	options := listStrings(item.Get("card_options"))
	if len(options) < minCardOptions {
		return nil
	}
	itemID := strOf(item.Get("id"))
	args := []string{
		attentionAskScript(), "post",
		"--producer-id", sid,
		"--producer-kind", "manager",
		"--dedup-key", cardDedupPrefix + itemID,
		"--payload", strOf(item.Get("text")),
	}
	if resolvesOn := item.Get("resolves_on"); pythonTruthy(resolvesOn) {
		args = append(args, "--context", "Resolves on: "+pythonStr(resolvesOn))
	}
	for _, label := range options {
		args = append(args, "--option", label)
	}
	if recommend := item.Get("card_recommend"); pythonTruthy(recommend) {
		args = append(args, "--recommend", pythonStr(recommend))
	}
	runCtx, cancel := context.WithTimeout(ctx, askTimeout())
	defer cancel()
	cmd := exec.CommandContext(runCtx, "python3", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if errorsAsExit(err, &exitErr) {
			fmt.Fprintf(errOut, "⚠️  could not post a card for %s (exit %d): %s %s\n",
				itemID, exitErr.ExitCode(),
				strings.TrimSpace(stdout.String()), strings.TrimSpace(stderr.String()))
			return nil
		}
		fmt.Fprintf(errOut, "⚠️  could not post a card for %s: %v\n", itemID, err)
		return nil
	}
	for _, line := range splitLines(stdout.String()) {
		if strings.HasPrefix(line, "ITEM_ID:") {
			value := strings.TrimSpace(strings.SplitN(line, ":", 2)[1])
			if value == "" {
				return nil
			}
			return &value
		}
	}
	return nil
}

// errorsAsExit reports whether err is an *exec.ExitError, storing it in target.
func errorsAsExit(err error, target **exec.ExitError) bool {
	exitErr, ok := err.(*exec.ExitError)
	if ok {
		*target = exitErr
	}
	return ok
}

// PollCard runs the in-process attention-ask poll for one item and returns its stdout.
// It is a package variable so the parity test can substitute the fixture's fake store.
var PollCard = func(ctx context.Context, itemID string) string {
	var stdout, stderr bytes.Buffer
	attentionaskpoll.Run(ctx, attentionaskpoll.ConfigFromEnv(), []string{itemID}, &stdout, &stderr)
	return stdout.String()
}

// pollCard reads one board card's state as (state, content).
func pollCard(ctx context.Context, itemID string) (string, string) {
	runCtx, cancel := context.WithTimeout(ctx, askTimeout())
	defer cancel()
	out := strings.TrimSpace(PollCard(runCtx, itemID))
	first := ""
	if out != "" {
		lines := splitLines(out)
		if len(lines) > 0 {
			first = strings.TrimSpace(lines[0])
		}
	}
	if strings.HasPrefix(first, "ANSWERED:") {
		return "answered", strings.TrimSpace(strings.SplitN(first, ":", 2)[1])
	}
	if strings.HasPrefix(first, "NOT_OPERATOR_ANSWERED:") {
		return "not-answered", strings.TrimSpace(strings.SplitN(first, ":", 2)[1])
	}
	if first == "OPEN" {
		return "open", ""
	}
	if out != "" {
		return "failed", out
	}
	return "failed", ""
}

// splitLines mimics Python's str.splitlines for the line shapes here.
func splitLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return strings.Split(text, "\n")
}

// warnNoCard warns on stderr that an asked-of-you carries no board card.
func warnNoCard(item *ordered, errOut io.Writer) {
	options := listStrings(item.Get("card_options"))
	itemID := strOf(item.Get("id"))
	if len(options) < minCardOptions {
		fmt.Fprintf(errOut,
			"⚠️  entry %s is an `asked-of-you` with %d option(s) — no card was posted, so "+
				"the operator cannot answer it and it can never close on an answer.\n"+
				"    A card carries at least %d options. Supply them and post:\n"+
				"      claude-wrapper open-items options "+
				"--id %s --option \"…\" --option \"…\" [--recommend \"…\"]\n",
			itemID, len(options), minCardOptions, itemID)
		return
	}
	fmt.Fprintf(errOut,
		"⚠️  entry %s has an option set but no board card — the store was unreachable "+
			"or refused the post. Nothing is lost; retry when it is back:\n"+
			"      claude-wrapper open-items card-sync\n",
		itemID)
}

// warnUnresolvableTask warns on stderr that a named task backs no file, or was not checked.
func warnUnresolvableTask(task any, taskPath any, dirs []string, errOut io.Writer) {
	if !pythonTruthy(task) || pythonTruthy(taskPath) {
		return
	}
	if len(dirs) > 0 {
		fmt.Fprintf(errOut,
			"⚠️  --task %s resolves to no file in any configured vault — the entry "+
				"will render as UNRESOLVABLE until a task by that title exists.\n",
			pythonRepr(pythonStr(task)))
		return
	}
	fmt.Fprintf(errOut,
		"⚠️  --task %s was NOT checked — no vault task dir was searchable "+
			"(vault-cli missing, or its config unreadable). The entry will render "+
			"as UNCHECKED.\n",
		pythonRepr(pythonStr(task)))
}

// configuredTaskDirs reads every configured vault's task directory from vault-cli.
func configuredTaskDirs(ctx context.Context) []string {
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "vault-cli", "--output", "json", "config", "list")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return []string{}
	}
	var vaults []map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &vaults); err != nil {
		return []string{}
	}
	dirs := []string{}
	for _, vault := range vaults {
		pathValue, _ := vault["path"].(string)
		path := expandHome(pathValue)
		sub, _ := vault["tasks_dir"].(string)
		if path != "" && sub != "" {
			dirs = append(dirs, filepath.Join(path, sub))
		}
	}
	return dirs
}

// taskDirsFor resolves the task dirs to search: --tasks-dir when given, else every vault.
func taskDirsFor(ctx context.Context, explicit []string) []string {
	candidates := []string{}
	if len(explicit) > 0 {
		for _, dir := range explicit {
			candidates = append(candidates, expandHome(dir))
		}
	} else {
		candidates = configuredTaskDirs(ctx)
	}
	dirs := []string{}
	for _, dir := range candidates {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

// livePanes is the set of live WezTerm pane ids, or (nil, false) when the query failed.
func livePanes(ctx context.Context) (map[string]bool, bool) {
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "wezterm", "cli", "list", "--format", "json")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return nil, false
	}
	var raw any
	decoder := json.NewDecoder(bytes.NewReader(stdout.Bytes()))
	decoder.UseNumber()
	if err := decoder.Decode(&raw); err != nil {
		return nil, false
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	panes := map[string]bool{}
	for _, entry := range list {
		object, ok := entry.(map[string]any)
		if !ok {
			return nil, false
		}
		paneID, ok := object["pane_id"]
		if !ok {
			return nil, false
		}
		panes[pythonStr(paneID)] = true
	}
	return panes, true
}

// classifyOrigin reports gone | live | unknown for an entry's recorded origin pane.
func classifyOrigin(item *ordered, panes map[string]bool, panesOK bool) string {
	pane := item.Get("origin_pane")
	if !pythonTruthy(pane) {
		return "unknown"
	}
	if !panesOK {
		return "unknown"
	}
	if panes[pythonStr(pane)] {
		return "live"
	}
	return "gone"
}

// forkedFrom detects a ledger copied to a new session id instead of started fresh.
func forkedFrom(ctx context.Context, sid string, doc *ordered) []string {
	warnings := []string{}
	origin := doc.Get("origin_session_id")
	if pythonTruthy(origin) && pythonStr(origin) != sid {
		warnings = append(warnings, fmt.Sprintf(
			"this ledger was created by session %s, not %s — it looks copied (/branch?)",
			firstChars(pythonStr(origin), 8), firstChars(sid, 8)))
	}
	mine := map[string]bool{}
	for _, item := range itemsOf(doc) {
		if strOf(item.Get("state")) == "open" {
			mine[strOf(item.Get("id"))] = true
		}
	}
	if len(mine) == 0 {
		return warnings
	}
	others, err := filepath.Glob(filepath.Join(Root, "*.json"))
	if err != nil {
		return warnings
	}
	sort.Strings(others)
	for _, other := range others {
		base := filepath.Base(other)
		if !strings.HasSuffix(base, ".json") {
			continue
		}
		otherSid := strings.TrimSuffix(base, ".json")
		if otherSid == sid {
			continue
		}
		raw, err := os.ReadFile(other)
		if err != nil {
			continue
		}
		otherDoc, err := parseOrderedJSON(ctx, raw)
		if err != nil {
			continue
		}
		shared := []string{}
		for _, item := range itemsOf(otherDoc) {
			if strOf(item.Get("state")) != "open" {
				continue
			}
			id := strOf(item.Get("id"))
			if mine[id] {
				shared = append(shared, id)
			}
		}
		if len(shared) == 0 {
			continue
		}
		sort.Strings(shared)
		shown := strings.Join(shared[:minInt(6, len(shared))], ", ")
		if len(shared) > 6 {
			shown += " …"
		}
		plural := "ies"
		if len(shared) == 1 {
			plural = "y"
		}
		warnings = append(warnings, fmt.Sprintf(
			"%d entr%s also live in session %s's ledger — the two have forked and "+
				"will diverge.\n"+
				"    shared ids: %s\n"+
				"    to reconcile, decide which side owns each entry and close the copy on "+
				"the other:\n"+
				"      close --id <id> --evidence \"reconciled: owned by session <owner-id>\"\n"+
				"    this script never picks a winner — a silent pick is the same "+
				"divergence bug wearing a different hat.",
			len(shared), plural, firstChars(otherSid, 8), shown))
	}
	return warnings
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
