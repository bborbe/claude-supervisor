// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import "math"

// Session is the `sessions` projection of a drawn row — the documented consumer
// view. `TaskTitle` is the task the row resolved to (the same value `cells[2]`
// renders); `TaskTitleReason` names why it is absent. Publishing both lets a
// consumer tell a row whose registry label drifted from its task title apart from
// a row that genuinely has no task — reading `label` alone, the two look
// identical and the resolved one reads as unresolvable.
type Session struct {
	SessionID       string   `json:"session_id"`
	Label           string   `json:"label"`
	Role            Role     `json:"role"`
	Subject         string   `json:"subject"`
	TaskTitle       string   `json:"task_title"`
	TaskTitleReason string   `json:"task_title_reason"`
	Parent          string   `json:"parent"`
	Bucket          Bucket   `json:"bucket"`
	Unblocks        string   `json:"unblocks"`
	// Age is the raw seconds the Inactive cell was rendered from, rounded to
	// three decimals so the sibling-group ordering is checkable against the
	// value that decided it. nil for a missing or infinite age: an infinite age
	// is not a duration, and a literal Infinity is not valid JSON.
	Age *float64 `json:"age"`
}

// BuildSessions projects the drawn rows into the consumer view. Pure.
func BuildSessions(rows []Row) []Session {
	out := make([]Session, 0, len(rows))
	for _, r := range rows {
		out = append(out, Session{
			SessionID:       r.SessionID,
			Label:           r.Label,
			Role:            r.Role,
			Subject:         r.Subject,
			TaskTitle:       r.TaskTitle,
			TaskTitleReason: r.TaskTitleReason,
			Parent:          r.Parent,
			Bucket:          r.Bucket,
			Unblocks:        r.Unblocks,
			Age:             roundAge(r.Age),
		})
	}
	return out
}

func roundAge(a *float64) *float64 {
	if a == nil || math.IsInf(*a, 0) || math.IsNaN(*a) {
		return nil
	}
	v := math.Round(*a*1000) / 1000
	return &v
}

// ManagersOf returns `{session id: name}` for every registry session the grouping
// calls a manager. The registry only: a heartbeat-only row is headless or a
// cluster pod, and owns no pane to carry an exit recorder.
func ManagersOf(registry map[string]string, g *Grouping) map[string]string {
	out := make(map[string]string, len(registry))
	for sid, name := range registry {
		if g.RoleOf(sid) == RoleManager {
			out[sid] = name
		}
	}
	return out
}
