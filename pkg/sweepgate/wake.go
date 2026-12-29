// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"sort"
	"strings"
)

// WakeInput is one tracked row's digest inputs, as the wake decision reads them.
//
// It carries every per-row input Digest hashes — status, phase, session, met,
// defer_date, blocked_by, operator_flagged, declared_wait, deferred and stuck —
// so a non-actionable change can name the input it moved. The row's name is the
// map key, not a field.
//
// ⚠️ A change to a field here is not automatically a wake. WakeActionable reads
// this struct field by field: `session` is carried for the reason text only and
// never wakes, and `stuck` wakes on its rising edge only.
type WakeInput struct {
	Status          string `json:"status"`
	Phase           string `json:"phase"`
	Session         string `json:"session"`
	Met             string `json:"met"`
	DeferDate       string `json:"defer_date"`
	BlockedBy       string `json:"blocked_by"`
	OperatorFlagged bool   `json:"operator_flagged"`
	DeclaredWait    string `json:"declared_wait"`
	Deferred        bool   `json:"deferred"`
	Stuck           bool   `json:"stuck"`
}

// WakeInputs builds the per-row wake inputs from one tick's tracked set.
func WakeInputs(tasks []Task) map[string]WakeInput {
	inputs := make(map[string]WakeInput, len(tasks))
	for _, task := range tasks {
		inputs[task.Name] = WakeInput{
			Status:          task.Status,
			Phase:           task.Phase,
			Session:         task.Session,
			Met:             task.Met,
			DeferDate:       task.DeferDate,
			BlockedBy:       blockedByKey(task.BlockedBy),
			OperatorFlagged: task.OperatorFlagged,
			DeclaredWait:    task.DeclaredWait,
			Deferred:        task.Deferred,
			Stuck:           task.Stuck,
		}
	}
	return inputs
}

// WakeActionable reports whether the digest change between prev and cur wakes
// the manager, and, when it does not, the reason the wake is skipped.
//
// A nil prev or cur is fail-open: the decision wakes, because a change with no
// baseline to compare against cannot be classified. A state file written before
// this field existed carries no wake map, so the first change after the upgrade
// wakes exactly as it did before.
//
// The decision is the digest-input list: a change to met, defer_date, deferred,
// blocked_by, operator_flagged, declared_wait, status or phase wakes; stuck
// wakes on its rising edge only; a row added wakes unless it is the other half
// of a rename (an added row whose inputs equal a removed row's). A row removed,
// a rename, a session change and a stuck falling wake nobody.
func WakeActionable(prev, cur map[string]WakeInput) (bool, string) {
	if prev == nil || cur == nil {
		return true, ""
	}
	reasons := make([]string, 0)
	removed := removedInputs(prev, cur)
	for name, c := range cur {
		if _, ok := prev[name]; ok {
			continue
		}
		// An added row whose inputs equal a removed row's is that row renamed,
		// not new work: the round acts on nothing.
		if index := indexOfInput(removed, c); index >= 0 {
			removed = append(removed[:index], removed[index+1:]...)
			reasons = append(reasons, "rename")
			continue
		}
		return true, ""
	}
	if len(removed) > 0 {
		reasons = append(reasons, "row removed")
	}
	for name, c := range cur {
		p, ok := prev[name]
		if !ok {
			continue
		}
		if wakeInputChanged(p, c) != "" {
			return true, ""
		}
		if reason := quietInputChanged(p, c); reason != "" {
			reasons = append(reasons, reason)
		}
	}
	return false, skipReason(reasons)
}

// removedInputs returns the inputs of the rows prev has and cur no longer does.
func removedInputs(prev, cur map[string]WakeInput) []WakeInput {
	removed := make([]WakeInput, 0)
	for name, p := range prev {
		if _, ok := cur[name]; !ok {
			removed = append(removed, p)
		}
	}
	return removed
}

// indexOfInput returns the index of the first input equal to want, or -1.
func indexOfInput(inputs []WakeInput, want WakeInput) int {
	for index, input := range inputs {
		if input == want {
			return index
		}
	}
	return -1
}

// wakeInputChanged names the first wake input a change moved, or the empty
// string when none of them moved. Stuck counts only on its rising edge: a row
// going stuck is the round's nudge, a row recovering is not.
func wakeInputChanged(prev, cur WakeInput) string {
	switch {
	case cur.Status != prev.Status:
		return "status"
	case cur.Phase != prev.Phase:
		return "phase"
	case cur.Met != prev.Met:
		return "met"
	case cur.DeferDate != prev.DeferDate:
		return "defer_date"
	case cur.BlockedBy != prev.BlockedBy:
		return "blocked_by"
	case cur.OperatorFlagged != prev.OperatorFlagged:
		return "operator_flagged"
	case cur.DeclaredWait != prev.DeclaredWait:
		return "declared_wait"
	case cur.Deferred != prev.Deferred:
		return "deferred"
	case cur.Stuck && !prev.Stuck:
		return "stuck"
	}
	return ""
}

// quietInputChanged names the first input a change moved that wakes nobody, or
// the empty string when none of them moved.
func quietInputChanged(prev, cur WakeInput) string {
	switch {
	case cur.Session != prev.Session:
		return "session"
	case prev.Stuck && !cur.Stuck:
		return "stuck cleared"
	}
	return ""
}

// skipReason renders the skip line's reason from the non-actionable changes,
// sorted and de-duplicated so the line is stable across map order.
func skipReason(reasons []string) string {
	if len(reasons) == 0 {
		return "no wake input changed"
	}
	sort.Strings(reasons)
	unique := reasons[:0]
	for _, reason := range reasons {
		if len(unique) == 0 || unique[len(unique)-1] != reason {
			unique = append(unique, reason)
		}
	}
	return strings.Join(unique, ", ")
}
