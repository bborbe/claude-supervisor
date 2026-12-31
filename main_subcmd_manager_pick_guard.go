// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/pickguard"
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
//	--payload <text> [--dedup-key <key>]   one card → one JSON Decision
//	--batch                                JSON lines {payload, dedup_key} on stdin → JSON lines
func init() {
	registerSubcommand("manager-pick-guard", runManagerPickGuard)
}

func runManagerPickGuard(argv []string) int {
	var payload, dedupKey string
	batch := false
	for i := 0; i < len(argv); i++ {
		switch argv[i] {
		case "--payload":
			if i+1 >= len(argv) {
				fmt.Fprintln(os.Stderr, "usage: claude-wrapper manager-pick-guard --payload <text> [--dedup-key <key>]")
				return 2
			}
			payload = argv[i+1]
			i++
		case "--dedup-key":
			if i+1 >= len(argv) {
				fmt.Fprintln(os.Stderr, "usage: claude-wrapper manager-pick-guard --dedup-key <key>")
				return 2
			}
			dedupKey = argv[i+1]
			i++
		case "--batch":
			batch = true
		default:
			fmt.Fprintf(os.Stderr, "manager-pick-guard: unknown argument %q\n", argv[i])
			return 2
		}
	}
	if batch {
		return runManagerPickGuardBatch()
	}
	if strings.TrimSpace(payload) == "" {
		fmt.Fprintln(os.Stderr, "usage: claude-wrapper manager-pick-guard --payload <text> [--dedup-key <key>]")
		return 2
	}
	return writeJSON(pickguard.Decide(payload, dedupKey))
}

type pickGuardBatchRecord struct {
	Payload  string `json:"payload"`
	DedupKey string `json:"dedup_key"`
}

func runManagerPickGuardBatch() int {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetEscapeHTML(false)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var record pickGuardBatchRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			fmt.Fprintf(os.Stderr, "manager-pick-guard: %v\n", err)
			return 2
		}
		if err := encoder.Encode(pickguard.Decide(record.Payload, record.DedupKey)); err != nil {
			fmt.Fprintf(os.Stderr, "manager-pick-guard: %v\n", err)
			return 2
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintf(os.Stderr, "manager-pick-guard: %v\n", err)
		return 2
	}
	return 0
}
