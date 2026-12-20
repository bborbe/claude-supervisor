// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package goalstall

import (
	"fmt"
	"strings"
)

// Reasons a verdict can carry.
const (
	ReasonUnchanged    = "unchanged"
	ReasonProbeInvalid = "probe-invalid"
)

// Verdict is the trigger verdict the round reads.
type Verdict struct {
	Goal         string         `json:"goal"`
	Trigger      bool           `json:"trigger"`
	Reason       string         `json:"reason,omitempty"`
	Unchanged    int            `json:"unchanged"`
	Threshold    int            `json:"threshold"`
	Digest       string         `json:"digest"`
	Round        string         `json:"round"`
	RecordedAt   string         `json:"recorded_at"`
	Criteria     []Criterion    `json:"criteria"`
	ProbeInvalid []ProbeInvalid `json:"probe_invalid,omitempty"`
}

// Evaluate records the round's entry into the state and returns the trigger
// verdict. A probe-invalid criterion triggers on the first round with its
// error quoted; otherwise the trigger fires when the digest is identical for
// threshold consecutive rounds.
func Evaluate(state *State, subject string, entry Entry, threshold int) Verdict {
	state.Subject = subject
	state.Upsert(entry)
	unchanged := 0
	if last := state.Last(); last != nil && last.Round == entry.Round {
		unchanged = state.UnchangedRounds()
		last.Unchanged = unchanged
	}
	verdict := Verdict{
		Goal:         subject,
		Unchanged:    unchanged,
		Threshold:    threshold,
		Digest:       entry.Digest,
		Round:        entry.Round,
		RecordedAt:   entry.RecordedAt,
		Criteria:     entry.Criteria,
		ProbeInvalid: entry.ProbeInvalid,
	}
	switch {
	case len(entry.ProbeInvalid) > 0:
		verdict.Trigger, verdict.Reason = true, ReasonProbeInvalid
	case len(entry.Criteria) > 0 && unchanged >= threshold:
		verdict.Trigger, verdict.Reason = true, ReasonUnchanged
	}
	return verdict
}

// Line renders the verdict as the one text line the round reads.
func (v Verdict) Line() string {
	if v.Trigger && v.Reason == ReasonProbeInvalid {
		parts := make([]string, 0, len(v.ProbeInvalid))
		for _, probe := range v.ProbeInvalid {
			parts = append(parts, probe.ID+": "+probe.Error)
		}
		return "trigger: " + v.Goal + " — probe-invalid " + strings.Join(parts, "; ")
	}
	if v.Trigger {
		return fmt.Sprintf("trigger: %s — unchanged %d round(s) (threshold %d)",
			v.Goal, v.Unchanged, v.Threshold)
	}
	return fmt.Sprintf("no-trigger: %s — unchanged %d round(s) (threshold %d)",
		v.Goal, v.Unchanged, v.Threshold)
}
