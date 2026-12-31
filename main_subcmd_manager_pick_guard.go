// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/pickguard"
	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// `claude-wrapper manager-pick-guard` — the two-way door check for a
// manager-raised attention card. It classifies the card's question by door
// (pkg/pickguard) and tells the posting site whether the card may be posted:
// a two-way question is stopped and the manager is told to decide it itself and
// record the decision.
//
// The posting sites that call it:
//   - `attention-ask post` / `post-batch` (bborbe/attention-controller) — the
//     manager's explicit card;
//   - the Stop-hook closer mirror `attention-log.py` (bborbe/claude) — the
//     manager's closer `pick —` line.
//
// Query forms:
//
//	(no args)                              JSON {payload, dedup_key} on stdin → one JSON Decision
//	--payload <text> [--dedup-key <key>]   one card → one JSON Decision (kept for tests/tools)
//	--batch                                JSON lines {payload, dedup_key} on stdin → JSON lines
//
// The posting sites pass the card payload on stdin, never as an argv value, so
// card text does not appear in the process list.
func init() {
	registerSubcommand("manager-pick-guard", runManagerPickGuard)
}

func runManagerPickGuard(argv []string) int {
	return managerPickGuardRun(argv, os.Stdin, os.Stdout, os.Stderr)
}

func managerPickGuardRun(argv []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var payload, dedupKey, sessionID, site string
	batch := false
	guardOnly := false
	for i := 0; i < len(argv); i++ {
		switch argv[i] {
		case "--payload":
			if i+1 >= len(argv) {
				fmt.Fprintln(stderr, "usage: claude-wrapper manager-pick-guard < stdin JSON {payload, dedup_key} (or --payload <text> [--dedup-key <key>])")
				return 2
			}
			payload = argv[i+1]
			i++
		case "--dedup-key":
			if i+1 >= len(argv) {
				fmt.Fprintln(stderr, "usage: claude-wrapper manager-pick-guard --dedup-key <key>")
				return 2
			}
			dedupKey = argv[i+1]
			i++
		case "--batch":
			batch = true
		case "--guard-only":
			guardOnly = true
		default:
			fmt.Fprintf(stderr, "manager-pick-guard: unknown argument %q\n", argv[i])
			return 2
		}
	}
	if batch {
		return runManagerPickGuardBatch(stdin, stdout, stderr)
	}
	if guardOnly {
		var record pickGuardBatchRecord
		if err := json.NewDecoder(stdin).Decode(&record); err != nil {
			fmt.Fprintf(stderr, "manager-pick-guard: %v\n", err)
			return 2
		}
		class := pickguard.MechanicalProtected(record.Payload)
		encoder := json.NewEncoder(stdout)
		if err := encoder.Encode(map[string]any{
			"protected": class != "",
			"class":     class,
			"ask":       pickguard.AskText(record.Payload),
		}); err != nil {
			return 2
		}
		return 0
	}
	if strings.TrimSpace(payload) == "" {
		// No --payload: read one JSON object from stdin, so card text never
		// appears in the process list.
		var record pickGuardBatchRecord
		if err := json.NewDecoder(stdin).Decode(&record); err != nil {
			fmt.Fprintf(stderr, "manager-pick-guard: %v\n", err)
			return 2
		}
		payload = record.Payload
		if dedupKey == "" {
			dedupKey = record.DedupKey
		}
		sessionID = record.SessionID
		site = record.Site
	}
	if strings.TrimSpace(payload) == "" {
		fmt.Fprintln(stderr, "usage: claude-wrapper manager-pick-guard < stdin JSON {payload, dedup_key, session_id, site} (or --payload <text> [--dedup-key <key>])")
		return 2
	}
	decision := pickguard.Decide(payload, dedupKey)
	if !decision.Allow {
		// The stop log: one append-only line per stopped card, written here so
		// neither posting site can forget it. --batch never writes it (a dry run
		// would fill it), and a --force post never reaches this check. A failed
		// write warns and never blocks or changes the verdict.
		record := pickguard.StopRecord{
			SessionID: sessionID,
			Site:      site,
			Class:     decision.Class,
			DedupKey:  dedupKey,
			Question:  payload,
		}
		if err := pickguard.AppendStop(pickGuardStopLogPath(), record); err != nil {
			fmt.Fprintf(stderr, "manager-pick-guard: stop log write failed (%v) — card still stopped\n", err)
		}
	}
	return writeDecisionJSON(stdout, decision)
}

type pickGuardBatchRecord struct {
	Payload   string `json:"payload"`
	DedupKey  string `json:"dedup_key"`
	SessionID string `json:"session_id"`
	Site      string `json:"site"`
}

// pickGuardStopLogPath is the stop log: one append-only JSONL file shared by
// both posting sites. SUPERVISOR_MANAGER_PICK_GUARD_STOP_LOG overrides it.
func pickGuardStopLogPath() string {
	if value := strings.TrimSpace(os.Getenv("SUPERVISOR_MANAGER_PICK_GUARD_STOP_LOG")); value != "" {
		return value
	}
	if dir := statehome.ServiceStateDir("manager-pick-guard"); dir != "" {
		return filepath.Join(dir, "stops.jsonl")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".local", "state", "claude-supervisor", "manager-pick-guard", "stops.jsonl")
	}
	return filepath.Join(home, ".local", "state", "claude-supervisor", "manager-pick-guard", "stops.jsonl")
}

func runManagerPickGuardBatch(stdin io.Reader, stdout, stderr io.Writer) int {
	scanner := bufio.NewScanner(stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var record pickGuardBatchRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			fmt.Fprintf(stderr, "manager-pick-guard: %v\n", err)
			return 2
		}
		if code := writeDecisionJSON(stdout, pickguard.Decide(record.Payload, record.DedupKey)); code != 0 {
			return code
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintf(stderr, "manager-pick-guard: %v\n", err)
		return 2
	}
	return 0
}

func writeDecisionJSON(w io.Writer, decision pickguard.Decision) int {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(decision); err != nil {
		return 2
	}
	return 0
}
