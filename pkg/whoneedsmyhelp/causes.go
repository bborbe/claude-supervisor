// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package whoneedsmyhelp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
)

// CausesState is the cause tally read from causes.json.
type CausesState struct {
	Counts map[string]json.Number
	Owners map[string]any
}

// emptyCauses is the empty tally.
func emptyCauses() CausesState {
	return CausesState{Counts: map[string]json.Number{}, Owners: map[string]any{}}
}

// readCauses reads the tally, or an empty one. A corrupt file is absent.
func (e *engine) readCauses() CausesState {
	raw, err := os.ReadFile(filepath.Join(e.cfg.CauseStateDir, "causes.json"))
	if err != nil && os.IsNotExist(err) && e.cfg.LegacyCauseStateDir != "" {
		raw, err = os.ReadFile(filepath.Join(e.cfg.LegacyCauseStateDir, "causes.json"))
	}
	if err != nil {
		return emptyCauses()
	}
	state, ok := decodeAnyMap(raw)
	if !ok {
		return emptyCauses()
	}
	return causesFromMap(state)
}

// causesFromMap extracts counts and owners from a decoded state object.
func causesFromMap(state map[string]any) CausesState {
	out := emptyCauses()
	if counts, ok := state["counts"].(map[string]any); ok {
		for key, value := range counts {
			if number, ok := value.(json.Number); ok {
				out.Counts[key] = number
			}
		}
	}
	if owners, ok := state["owners"].(map[string]any); ok {
		out.Owners = owners
	}
	return out
}

// unownedCauses returns classes at or over the threshold that no task owns.
func unownedCauses(state CausesState, threshold int) []string {
	out := make([]string, 0)
	for cause, raw := range state.Counts {
		count, err := raw.Float64()
		if err != nil || count < float64(threshold) {
			continue
		}
		if pyTruthy(state.Owners[cause]) {
			continue
		}
		out = append(out, cause)
	}
	sort.Strings(out)
	return out
}

// countDisplay renders a cause's day count the way the Python prints it.
func countDisplay(state CausesState, cause string) string {
	if raw, ok := state.Counts[cause]; ok {
		return raw.String()
	}
	return "0"
}
