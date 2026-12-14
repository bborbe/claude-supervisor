// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package serviceguard

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

// requiredKeys are the fields every entry must carry.
var requiredKeys = []string{"max_footprint_mb", "task", "vault"}

// Run is `service-guard [--config PATH] [--apply] [--json]`.
func Run(argv []string, out, errOut io.Writer, runner Runner, sleep Sleep) int {
	config := defaultConfig()
	apply := false
	asJSONOut := false
	for index := 0; index < len(argv); index++ {
		switch argv[index] {
		case "--config":
			if index+1 < len(argv) {
				config = argv[index+1]
				index++
			}
		case "--apply":
			apply = true
		case "--json":
			asJSONOut = true
		default:
			fmt.Fprintf(errOut, "unrecognized arguments: %s\n", argv[index])
			return 1
		}
	}

	earlyExit := func(line, reason string, code int) int {
		// ⚠️ `--json` must hold on EVERY exit, not only the measured one — a JSON caller
		// needs the structured answer exactly when the config is wrong.
		if asJSONOut {
			payload := map[string]any{"readings": []Reading{}, "outcomes": []string{}}
			if reason != "" {
				payload["error"] = reason
			}
			encoded, _ := asJSON(payload)
			fmt.Fprintln(out, encoded)
		} else {
			fmt.Fprintln(out, line)
		}
		return code
	}

	if !osExists(config) {
		return earlyExit("service-guard: no config", "", 0)
	}
	body, readErr := os.ReadFile(config)
	if readErr != nil {
		reason := fmt.Sprintf("unreadable config %s: %v", config, readErr)
		return earlyExit("service-guard: REFUSED — "+reason, reason, 1)
	}
	var raw any
	if err := json.Unmarshal(body, &raw); err != nil {
		reason := fmt.Sprintf("unreadable config %s: %v", config, err)
		return earlyExit("service-guard: REFUSED — "+reason, reason, 1)
	}
	services, isList := raw.([]any)
	if !isList {
		reason := fmt.Sprintf("config must be a JSON list of service entries (%s)", config)
		return earlyExit("service-guard: REFUSED — "+reason, reason, 1)
	}
	entries := make([]map[string]any, 0, len(services))
	for _, item := range services {
		entry, isObject := item.(map[string]any)
		if !isObject {
			entry = map[string]any{}
		}
		entries = append(entries, entry)
	}
	if refusal := validate(services); refusal != "" {
		reason := fmt.Sprintf("%s (%s)", refusal, config)
		return earlyExit("service-guard: REFUSED — "+reason, reason, 1)
	}

	readings := make([]Reading, 0, len(entries))
	for _, entry := range entries {
		readings = append(readings, Measure(entry, runner, sleep))
	}
	outcomes := []string{}
	reopenFailed := false
	if apply {
		for index, entry := range entries {
			if readings[index].State != StateBreach {
				continue
			}
			outcome, err := reopen(entry, runner)
			if err != nil {
				reopenFailed = true
				outcomes = append(outcomes, fmt.Sprintf("service-guard: %s REOPEN FAILED — %v",
					DisplayName(entry), err))
				continue
			}
			outcomes = append(outcomes, outcome)
		}
	}

	if asJSONOut {
		encoded, _ := asJSON(map[string]any{"readings": readings, "outcomes": outcomes})
		fmt.Fprintln(out, encoded)
	} else {
		for _, reading := range readings {
			fmt.Fprintln(out, reading.Line())
			for _, detail := range reading.DetailLines() {
				fmt.Fprintln(out, detail)
			}
		}
		for _, outcome := range outcomes {
			fmt.Fprintln(out, outcome)
		}
	}
	// A structured flag, never a substring scan: an outcome line echoes the task title,
	// and a title containing "FAILED" must not fail a clean reopen.
	failed := reopenFailed
	for _, reading := range readings {
		if reading.State == StateUnknown {
			failed = true
		}
	}
	if failed {
		return 1
	}
	return 0
}

// defaultConfig is the live store, overridable with `--config`.
func defaultConfig() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ".claude/state/service-guard.json"
	}
	return home + "/.claude/state/service-guard.json"
}

// validate returns a refusal for a malformed config, or "" when every entry is usable.
func validate(services []any) string {
	for index, item := range services {
		entry, isObject := item.(map[string]any)
		if !isObject {
			return fmt.Sprintf("entry %d is not an object", index)
		}
		missing := []string{}
		for _, key := range requiredKeys {
			if _, present := entry[key]; !present {
				missing = append(missing, key)
			}
		}
		if len(missing) > 0 {
			return fmt.Sprintf("entry %d missing %s", index, strings.Join(missing, ", "))
		}
		_, hasLabel := entry["label"]
		_, hasMatch := entry["match"]
		if !hasLabel && !hasMatch {
			return fmt.Sprintf("entry %d needs a label or a match", index)
		}
		if hasMatch {
			match, isObject := entry["match"].(map[string]any)
			if !isObject {
				return fmt.Sprintf("entry %d match must be an object", index)
			}
			pattern, isString := match["pgrep"].(string)
			if !isString || strings.TrimSpace(pattern) == "" {
				return fmt.Sprintf("entry %d match.pgrep must be a non-empty string", index)
			}
			// Reaches `pgrep` argv: a leading dash would be read as a flag.
			if strings.HasPrefix(pattern, "-") {
				return fmt.Sprintf("entry %d match.pgrep must not start with '-'", index)
			}
			if !hasLabel {
				if name, ok := entry["name"].(string); !ok || strings.TrimSpace(name) == "" {
					return fmt.Sprintf("entry %d needs a name (or label) alongside match", index)
				}
			}
		}
		nameKey := "label"
		if !hasLabel {
			nameKey = "name"
		}
		for _, key := range []string{nameKey, "task", "vault"} {
			value, isString := entry[key].(string)
			if !isString || strings.TrimSpace(value) == "" {
				return fmt.Sprintf("entry %d %s must be a non-empty string", index, key)
			}
			if strings.HasPrefix(value, "-") {
				return fmt.Sprintf("entry %d %s must not start with '-'", index, key)
			}
		}
		if enabled, present := entry["enabled"]; present {
			if _, isBool := enabled.(bool); !isBool {
				return fmt.Sprintf("entry %d enabled must be true or false", index)
			}
		}
		for _, key := range []string{"max_footprint_mb", "max_cpu_pct"} {
			value, present := entry[key]
			if !present {
				continue
			}
			// `bool` is not a number here: `true` would pass as a 1 MB bar.
			limit, isNumber := value.(float64)
			if !isNumber {
				return fmt.Sprintf("entry %d %s is not a number", index, key)
			}
			// A bar of zero or below makes every healthy reading a BREACH.
			if limit <= 0 {
				return fmt.Sprintf("entry %d %s must be greater than 0", index, key)
			}
		}
	}
	return ""
}

// reopen reopens the owning task when it is terminal, returning a one-line outcome.
//
// ⚠️ **The status write goes LAST**, because it is the one that ends the retry: a row is
// reopened only while it reads terminal. With status last, any earlier failure leaves the
// row terminal and the next round repeats the whole reopen; with it anywhere earlier, a
// later failure would leave a non-terminal row the next round skips as "already open",
// never repaired.
func reopen(service map[string]any, runner Runner) (string, error) {
	vault, _ := service["vault"].(string)
	task, _ := service["task"].(string)
	name := DisplayName(service)
	base := []string{"vault-cli", "--vault", vault, "task"}
	status, err := taskStatus(base, task, runner)
	if err != nil {
		return "", err
	}
	if status == "aborted" {
		return fmt.Sprintf("service-guard: %s owning row is aborted — not reopened "+
			"(an operator rejection stands)", name), nil
	}
	if status != "completed" {
		return fmt.Sprintf("service-guard: %s owning row already open (status: %s)", name, status), nil
	}
	for _, command := range [][]string{
		append(append([]string{}, base...), "set", task, "phase", "execution"),
		append(append([]string{}, base...), "clear", task, "completed_date"),
		append(append([]string{}, base...), "set", task, "status", "in_progress"),
	} {
		if _, writeErr := runner(command); writeErr != nil {
			return "", fmt.Errorf("reopen write failed: %w", writeErr)
		}
	}
	return fmt.Sprintf("service-guard: %s REOPENED %q (was %s)", name, task, status), nil
}

// taskStatus reads the owning row's status.
//
// `--output json` exits 0 on an unknown task and carries the error in the payload, so a
// missing `value` is a failure — never an "already open" row.
func taskStatus(base []string, task string, runner Runner) (string, error) {
	command := append(append([]string{}, base...), "get", task, "status", "--output", "json")
	out, err := runner(command)
	if err != nil {
		return "", fmt.Errorf("status read failed: %w", err)
	}
	var payload map[string]any
	if jsonErr := json.Unmarshal([]byte(out), &payload); jsonErr != nil {
		return "", fmt.Errorf("unparseable status read: %w", jsonErr)
	}
	value, isString := payload["value"].(string)
	if !isString || value == "" {
		return "", fmt.Errorf("status read failed: %v", payload["error"])
	}
	return value, nil
}
