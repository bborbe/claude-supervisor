// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package nextfocus

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// readTextUTF8 mirrors the Python's read_text: never raises, never returns "" for a
// miss. A non-UTF-8 file is `unreadable (UnicodeDecodeError)` — the three-valued rule
// renders it unread instead of crashing the tick.
func readTextUTF8(path string) (string, string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if stderrors.Is(err, os.ErrNotExist) {
			return "", "missing"
		}
		return "", "unreadable (" + pythonErrorName(err) + ")"
	}
	if !utf8.Valid(raw) {
		return "", "unreadable (UnicodeDecodeError)"
	}
	return string(raw), ""
}

func pythonErrorName(err error) string {
	switch {
	case stderrors.Is(err, os.ErrPermission):
		return "PermissionError"
	case stderrors.Is(err, os.ErrNotExist):
		return "FileNotFoundError"
	}
	var errno syscall.Errno
	if stderrors.As(err, &errno) {
		switch errno {
		case syscall.EISDIR:
			return "IsADirectoryError"
		case syscall.EACCES, syscall.EPERM:
			return "PermissionError"
		}
	}
	return "OSError"
}

// wrapperBinary is the compiled wrapper that carries the ported leaf verbs.
// `CLAUDE_WRAPPER_BIN` is the seam a test (or a host with a non-standard install)
// overrides — the same convention `fleet-keeper` and `stalled-tab-restart.py` use.
func wrapperBinary() string {
	if value := os.Getenv("CLAUDE_WRAPPER_BIN"); value != "" {
		return value
	}
	return "/opt/homebrew/bin/claude-wrapper"
}

// ReadCapacity returns (live, target, source). `unknown` is a value, never `0`, and
// each half is filled independently: a caller passing only `--live` must not have that
// value replaced by a re-run of the script it was meant to override.
func ReadCapacity(ctx context.Context, live, target *int, plugin string) (*int, *int, string) {
	_ = plugin // the Python reads --plugin here and never uses it; kept for parity
	fromFlags := live != nil && target != nil
	if live == nil {
		value, err := runWrapperInt(ctx, "worker-sessions", "--count")
		if err != nil {
			return live, target, "unknown"
		}
		live = &value
	}
	if target == nil {
		value, err := runWrapperInt(ctx, "worker-target")
		if err != nil {
			return live, target, "unknown"
		}
		target = &value
	}
	if fromFlags {
		return live, target, "flags"
	}
	return live, target, "scripts"
}

func runWrapperInt(ctx context.Context, args ...string) (int, error) {
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, wrapperBinary(), args...)
	out, err := cmd.Output()
	// A non-zero exit still parses its stdout, exactly as `subprocess.run` did; only a
	// start failure/timeout or an unparseable stdout is a failed read.
	var exitErr *exec.ExitError
	if err != nil && !stderrors.As(err, &exitErr) {
		return 0, err
	}
	value, convErr := strconv.Atoi(strings.TrimSpace(string(out)))
	if convErr != nil {
		return 0, convErr
	}
	return value, nil
}

// ReadAlerts returns `firing` / `clear` / `unread` / `unavailable` — never a number
// that could be `0`. The default script lives inside the vault (the operator's
// declared alert source); `--alerts-script` keeps it outside vault content.
func ReadAlerts(ctx context.Context, vault, script string) (string, []string) {
	scriptPath := script
	if scriptPath == "" {
		scriptPath = filepath.Join(vault, ".claude", "scripts", "prometheus-alerts.sh")
	}
	if _, err := os.Stat(scriptPath); err != nil {
		return "unavailable", []string{}
	}
	runCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "bash", scriptPath)
	out, err := cmd.Output()
	if err != nil {
		return "unread", []string{}
	}
	lines := make([]string, 0)
	for _, raw := range splitLines(string(out)) {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	totalIndex := -1
	for i, line := range lines {
		if strings.HasPrefix(strings.ToLower(line), "total active alerts:") {
			totalIndex = i
		}
	}
	if totalIndex < 0 {
		return "unread", []string{}
	}
	count, ok := parseAlertCount(lines[totalIndex])
	if !ok {
		return "unread", []string{}
	}
	if count == 0 {
		return "clear", []string{}
	}
	detail := make([]string, 0)
	for _, line := range lines {
		if !strings.HasPrefix(strings.ToLower(line), "total active alerts:") {
			detail = append(detail, line)
		}
	}
	if len(detail) > 3 {
		detail = detail[:3]
	}
	if len(detail) == 0 {
		detail = []string{fmt.Sprintf("%d active alerts", count)}
	}
	return "firing", detail
}

func parseAlertCount(line string) (int, bool) {
	digits := make([]byte, 0)
	started := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if ch >= '0' && ch <= '9' {
			digits = append(digits, ch)
			started = true
			continue
		}
		if started {
			break
		}
	}
	if len(digits) == 0 {
		return 0, false
	}
	count, err := strconv.Atoi(string(digits))
	if err != nil {
		return 0, false
	}
	return count, true
}

// ReadActualShares returns ({objective name: percent}, state) over the week containing
// day. `state` is `ok` / `unavailable` (no script) / `unread` (ran and failed) /
// `empty` (no finished tasks). A failed read is never `{}`.
//
// The vault's own `task-lineage.py` is the operator's declared source — a
// vault-resident script, executed with the same `python3 -I` the Python used.
func ReadActualShares(ctx context.Context, vault string, day time.Time) (map[string]float64, string) {
	script := filepath.Join(vault, ".claude", "scripts", "task-lineage.py")
	if _, err := os.Stat(script); err != nil {
		return nil, "unavailable"
	}
	lo, hi := WeekBounds(day)
	runCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "python3", "-I", script,
		"--vault", vault, "--from", lo, "--to", hi, "--json")
	out, err := cmd.Output()
	if err != nil {
		return nil, "unread"
	}
	var data struct {
		Population   float64            `json:"population"`
		PerObjective map[string]float64 `json:"per_objective"`
	}
	if json.Unmarshal(out, &data) != nil {
		return nil, "unread"
	}
	if data.Population <= 0 {
		return nil, "empty"
	}
	shares := make(map[string]float64, len(data.PerObjective))
	for name, value := range data.PerObjective {
		shares[name] = 100.0 * value / data.Population
	}
	return shares, "ok"
}

// LegacyDismissedDir is where dismissals lived before the move off `~/.claude/state`.
func LegacyDismissedDir() string {
	return filepath.Join(homeDir(), ".claude", "state", "next-focus-dismissed")
}

// LoadDismissals returns the durable `leave it out` answers and any notes. The default
// reads the current directory first and then the legacy one, so an answer recorded
// before the move still suppresses its row; a `card_key` in the current directory wins
// over the legacy record. An explicit stateDir reads only that directory.
func LoadDismissals(stateDir string) ([]map[string]any, []string) {
	dirs := []string{DefaultDismissedDir(), LegacyDismissedDir()}
	if stateDir != "" {
		dirs = []string{stateDir}
	}
	records := make([]map[string]any, 0)
	notes := make([]string, 0)
	seenKeys := map[string]bool{}
	for _, dir := range dirs {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		names := readJSONNames(dir)
		for _, name := range names {
			record, note := readDismissal(filepath.Join(dir, name), name, seenKeys)
			if note != "" {
				notes = append(notes, note)
			}
			if record != nil {
				seenKeys[fmt.Sprint(record["card_key"])] = true
				records = append(records, record)
			}
		}
	}
	return records, notes
}

func readJSONNames(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".json") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return names
}

func readDismissal(path, name string, seenKeys map[string]bool) (map[string]any, string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Sprintf("dismissal %s: unreadable (%s)", name, pythonErrorName(err))
	}
	if !utf8.Valid(raw) {
		return nil, fmt.Sprintf("dismissal %s: unreadable (UnicodeDecodeError)", name)
	}
	var parsed any
	if json.Unmarshal(raw, &parsed) != nil {
		return nil, fmt.Sprintf("dismissal %s: unreadable (JSONDecodeError)", name)
	}
	record, ok := parsed.(map[string]any)
	if !ok {
		return nil, fmt.Sprintf("dismissal %s: no card_key", name)
	}
	cardKey, isString := record["card_key"].(string)
	if !isString || cardKey == "" {
		return nil, fmt.Sprintf("dismissal %s: no card_key", name)
	}
	if seenKeys[cardKey] {
		return nil, ""
	}
	return record, ""
}
