// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package roundreadings

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
)

// The four answers `InFlight` can give.
const (
	// FlightInFlight means the worker is actively working.
	FlightInFlight = "in-flight"
	// FlightParked means the worker is waiting on a person.
	FlightParked = "parked"
	// FlightQuiet means nothing has happened for a while and nothing is waiting.
	FlightQuiet = "quiet"
	// FlightUnread means no limb could measure anything. A failed read is not a
	// measurement, and the drive leg's own rule forbids reading absence as quiet.
	FlightUnread = "unread"
)

// ToolMarkerWindow is how long an open tool marker counts as work in flight. Open
// PAST the window is not a drop — that is the stuck path's shape.
const ToolMarkerWindow = 20 * 60

// LiveWindow is how fresh a transcript must be to count as work in flight.
const LiveWindow = 5 * 60

// InFlight returns the drive leg's verdict and the limb that produced it.
//
// Limb 1 is decisive on `shell` and `waiting` and falls through on everything
// else; limb 2 answers while a tool marker is open; limb 3 always answers.
//
// ⚠️ The carve-out is limb 1's: a `run_in_background` watcher outlives the turn,
// so a `shell` whose newest `Stop` declares an `⏰ Ends:` slot falls through
// rather than dropping the row.
//
// `now` and `transcriptAge` are injected so the verdict is a pure function of its
// inputs — the Python took both as arguments for the same reason.
func InFlight(
	sessionIDs []string,
	registry map[string]map[string]interface{},
	attentionDir string,
	now float64,
	transcriptAge func(string) float64,
) (string, string) {
	for _, sessionID := range sessionIDs {
		switch registryStatus(sessionID, registry) {
		case "shell":
			// The carve-out: a background watcher outlives the turn, so a shell
			// whose newest Stop declares an `⏰ Ends:` slot falls through to limb 2
			// instead of dropping the row.
			if _, parked := EndsSlot(sessionID, attentionDir); parked {
				break
			}
			return FlightInFlight, "limb 1 (registry: shell)"
		case "waiting":
			return FlightParked, "limb 1 (registry: waiting)"
		}
	}

	if verdict, limb, found := toolMarkerLimb(sessionIDs, attentionDir, now); found {
		return verdict, limb
	}

	return transcriptLimb(sessionIDs, transcriptAge)
}

// registryStatus reads one session's status, "" when the registry or the record
// is absent. `unreadable` in the caller counts exactly this case.
func registryStatus(sessionID string, registry map[string]map[string]interface{}) string {
	if registry == nil {
		return ""
	}
	record, ok := registry[sessionID]
	if !ok {
		return ""
	}
	return asString(record["status"])
}

// toolMarkerLimb is limb 2: an open tool marker younger than ToolMarkerWindow
// means work in flight. An open marker PAST the window is deliberately not a
// verdict — that is the stuck path's shape, not this leg's.
func toolMarkerLimb(sessionIDs []string, attentionDir string, now float64) (string, string, bool) {
	for _, sessionID := range sessionIDs {
		body, err := os.ReadFile(filepath.Join(attentionDir, sessionID+".tool.json"))
		if err != nil {
			continue
		}
		var record map[string]interface{}
		if err := json.Unmarshal(body, &record); err != nil {
			continue
		}
		if asString(record["state"]) != "open" {
			continue
		}
		age := float64(ToolMarkerWindow)
		if ts, ok := asNumber(record["ts"]); ok {
			age = now - ts
		}
		if age >= float64(ToolMarkerWindow) {
			continue
		}
		tool := asString(record["tool"])
		if tool == "" {
			tool = "tool"
		}
		return FlightInFlight, fmt.Sprintf(
			"limb 2 (tool.json state=open %d min, %s)", int(age/60), tool), true
	}

	return "", "", false
}

// transcriptLimb is limb 3: the freshest transcript age decides. It always
// answers, so `unread` here means nothing was measurable at all.
func transcriptLimb(
	sessionIDs []string,
	transcriptAge func(string) float64,
) (string, string) {
	freshest := math.Inf(1)
	for _, sessionID := range sessionIDs {
		age := transcriptAge(sessionID)
		if age >= math.Inf(1) {
			continue
		}
		if age < float64(LiveWindow) {
			return FlightInFlight, fmt.Sprintf("limb 3 (transcript %ds)", int(age))
		}
		freshest = math.Min(freshest, age)
	}
	if !math.IsInf(freshest, 1) {
		return FlightQuiet, fmt.Sprintf("limb 3 (transcript %ds)", int(freshest))
	}

	// No id at all, or nothing readable: `unread`, never `quiet`. A failed read
	// is not a measurement, and reading absence as quiet is the silent direction.
	return FlightUnread, "no readable limb"
}
