// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// The five coverage states, in the order the Python rendered them. A kind/role
// pair present in the census emits all five, a missing state as 0.
var fleetStates = []string{"live", "absent", "unknown", "parked", "held"}

// Render produces the Prometheus exposition text for one census run.
//
// It counts every counter from c.Sessions, so the counters cannot disagree with
// the series. It refuses to emit a label outside the closed enum: a label the
// dashboard does not know is the failure this check exists to stop.
func Render(ctx context.Context, c Census) (string, error) {
	var out strings.Builder
	if err := renderSessions(ctx, &out, c.Sessions); err != nil {
		return "", err
	}
	renderTotal(&out, c.Sessions)
	renderLastSuccess(&out, c.Now)
	renderDefaulted(&out, c.Sessions)
	renderInvalid(&out, c.Sessions)
	renderManagerNamed(&out, c.Sessions)
	if err := renderTokens(ctx, &out, c.Sessions); err != nil {
		return "", err
	}
	renderFleetRows(&out, c.Fleet)
	if c.Fleet != nil && len(c.Fleet.Ages) > 0 {
		renderAbsentAge(&out, c.Fleet.Ages)
	}
	if c.Kills != nil {
		renderStartupKills(&out, *c.Kills)
	}
	renderCensusOK(&out, c.Fleet)
	renderPartial(&out, c.Partial)
	return out.String(), nil
}

// writeHeader writes a family's HELP and TYPE lines.
func writeHeader(out *strings.Builder, help, name string) {
	fmt.Fprintf(out, "# HELP %s %s\n", name, help)
	fmt.Fprintf(out, "# TYPE %s gauge\n", name)
}

// renderSessions renders the (kind, mode, role, task_mode) tuple counts.
func renderSessions(ctx context.Context, out *strings.Builder, sessions []Session) error {
	counts := make(map[[4]string]int, len(sessions))
	for _, session := range sessions {
		if !InEnum(session.Kind, Kinds) || !InEnum(session.Mode, Modes) ||
			!InEnum(session.Role, Roles) || !InEnum(session.TaskMode, TaskModes) {
			return errors.Errorf(ctx, "label outside enum: %s/%s/%s/%s (session %s)",
				session.Kind, session.Mode, session.Role, session.TaskMode, session.SessionID)
		}
		counts[[4]string{session.Kind, session.Mode, session.Role, session.TaskMode}]++
	}
	keys := make([][4]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return tupleLess(keys[i], keys[j]) })
	writeHeader(out, "Live Claude Code sessions by kind, mode, role and task_mode.", "claude_sessions")
	for _, key := range keys {
		fmt.Fprintf(out, "claude_sessions{kind=%q,mode=%q,role=%q,task_mode=%q} %d\n",
			key[0], key[1], key[2], key[3], counts[key])
	}
	return nil
}

// tupleLess orders two (kind, mode, role, task_mode) tuples by their four
// strings in order.
func tupleLess(a, b [4]string) bool {
	for i := 0; i < len(a); i++ {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// renderTotal renders the total session count.
func renderTotal(out *strings.Builder, sessions []Session) {
	writeHeader(out, "Live Claude Code sessions (registry entries with a live pid).", "claude_sessions_total")
	fmt.Fprintf(out, "claude_sessions_total %d\n", len(sessions))
}

// renderLastSuccess renders the injected clock as the run's timestamp.
func renderLastSuccess(out *strings.Builder, now time.Time) {
	writeHeader(out, "Unix time of the last census.", "claude_session_census_last_success_timestamp_seconds")
	fmt.Fprintf(out, "claude_session_census_last_success_timestamp_seconds %d\n", now.Unix())
}

// renderDefaulted renders the two default axes, kind then mode.
func renderDefaulted(out *strings.Builder, sessions []Session) {
	kind, mode := 0, 0
	for _, session := range sessions {
		if session.DefaultedKind {
			kind++
		}
		if session.DefaultedMode {
			mode++
		}
	}
	writeHeader(out,
		"Sessions whose kind or mode came from the documented default because the source field was absent.",
		"claude_session_census_defaulted_sessions")
	fmt.Fprintf(out, "claude_session_census_defaulted_sessions{axis=%q} %d\n", AxisKind, kind)
	fmt.Fprintf(out, "claude_session_census_defaulted_sessions{axis=%q} %d\n", AxisMode, mode)
}

// renderInvalid renders the two invalid reasons, entrypoint then
// manager_headless.
func renderInvalid(out *strings.Builder, sessions []Session) {
	entrypoint, managerHeadless := 0, 0
	for _, session := range sessions {
		if session.InvalidEntrypoint {
			entrypoint++
		}
		if session.InvalidManagerHeadless {
			managerHeadless++
		}
	}
	writeHeader(out,
		"Sessions that could not be classified (never exported as unknown).",
		"claude_session_census_invalid_sessions")
	fmt.Fprintf(out, "claude_session_census_invalid_sessions{reason=%q} %d\n", ReasonEntrypoint, entrypoint)
	fmt.Fprintf(out, "claude_session_census_invalid_sessions{reason=%q} %d\n", ReasonManagerHeadless, managerHeadless)
}

// renderManagerNamed counts the sessions whose registry name resolved to a
// manager.
func renderManagerNamed(out *strings.Builder, sessions []Session) {
	named := 0
	for _, session := range sessions {
		if session.ManagerNamed {
			named++
		}
	}
	writeHeader(out,
		"Sessions whose registry name resolves to a manager (the root, or a subject page), counted whether or not an anchor page also classifies them.",
		"claude_session_census_manager_named_sessions")
	fmt.Fprintf(out, "claude_session_census_manager_named_sessions %d\n", named)
}

// renderTokens renders the per-session output tokens, sorted by session id. A
// later session with the same id replaces the earlier one, so no duplicate
// series can be produced.
func renderTokens(ctx context.Context, out *strings.Builder, sessions []Session) error {
	byID := make(map[string]Session, len(sessions))
	ids := make([]string, 0, len(sessions))
	for _, session := range sessions {
		if session.SessionID == "" {
			continue
		}
		if _, seen := byID[session.SessionID]; !seen {
			ids = append(ids, session.SessionID)
		}
		byID[session.SessionID] = session
	}
	sort.Strings(ids)
	for _, id := range ids {
		if err := validateTokenSession(ctx, id, byID[id]); err != nil {
			return err
		}
	}
	writeHeader(out, "Output tokens per live session over the last 15 minutes.", "claude_session_output_tokens")
	for _, id := range ids {
		session := byID[id]
		fmt.Fprintf(out, "claude_session_output_tokens{session_id=%q,role=%q,census_role=%q,kind=%q} %d\n",
			id, binaryRole(session.Role), session.Role, session.Kind, session.OutputTokens)
	}
	return nil
}

// validateTokenSession refuses a token line whose labels are outside the enum.
func validateTokenSession(ctx context.Context, id string, session Session) error {
	fold := binaryRole(session.Role)
	if !InEnum(session.Kind, Kinds) || !InEnum(session.Role, Roles) ||
		!InEnum(fold, []string{RoleManager, KindWorker}) {
		return errors.Errorf(ctx,
			"label outside enum: role=%q census_role=%q kind=%q (session %s)",
			fold, session.Role, session.Kind, id)
	}
	return nil
}

// binaryRole is the token family's binary fold: a manager is manager, and
// everything else — agent, human, unknown — is worker, so the two shares always
// sum to 100%.
func binaryRole(role string) string {
	if role == RoleManager {
		return RoleManager
	}
	return KindWorker
}

// renderFleetRows renders every kind/role pair present with all five states.
func renderFleetRows(out *strings.Builder, fleet *Fleet) {
	writeHeader(out,
		"Flagged rows by kind, role and coverage state. Coverage is live/(live+absent+unknown); parked and held are excluded from the denominator.",
		"claude_fleet_rows")
	if fleet == nil {
		return
	}
	for _, kind := range sortedKeys(fleet.Counts) {
		for _, role := range sortedKeys(fleet.Counts[kind]) {
			for _, state := range fleetStates {
				fmt.Fprintf(out, "claude_fleet_rows{kind=%q,role=%q,state=%q} %d\n",
					kind, role, state, fleet.Counts[kind][role][state])
			}
		}
	}
}

// renderAbsentAge renders the nearest-rank p50/p90 of each role's absent rows.
func renderAbsentAge(out *strings.Builder, ages map[string][]float64) {
	writeHeader(out,
		"Time-to-open of `absent` rows, measured from the last session's exit. Present only while a role has absent rows.",
		"claude_fleet_absent_age_seconds")
	for _, role := range sortedKeys(ages) {
		for _, quantile := range []struct {
			label string
			value float64
		}{{"0.5", 0.5}, {"0.9", 0.9}} {
			age, ok := Quantile(ages[role], quantile.value)
			if !ok {
				continue
			}
			fmt.Fprintf(out, "claude_fleet_absent_age_seconds{role=%q,quantile=%q} %d\n",
				role, quantile.label, int64(age))
		}
	}
}

// renderStartupKills renders the startup-kill count.
func renderStartupKills(out *strings.Builder, kills int) {
	writeHeader(out, "Spawns terminated at the startup deadline since local midnight.", "claude_fleet_startup_kills")
	fmt.Fprintf(out, "claude_fleet_startup_kills %d\n", kills)
}

// renderCensusOK renders 1 when the fleet family was published, 0 when the
// classifier was unavailable.
func renderCensusOK(out *strings.Builder, fleet *Fleet) {
	writeHeader(out,
		"1 when this run published claude_fleet_rows, 0 when the classifier was unavailable (the run's ok line names why).",
		"claude_fleet_rows_census_ok")
	value := 0
	if fleet != nil {
		value = 1
	}
	fmt.Fprintf(out, "claude_fleet_rows_census_ok %d\n", value)
}

// renderPartial renders the partial-run marker.
func renderPartial(out *strings.Builder, partial bool) {
	writeHeader(out,
		"1 when a bounded reader did not finish, so this push carries only the series it could compute; 0 on a clean run.",
		"claude_session_census_partial")
	value := 0
	if partial {
		value = 1
	}
	fmt.Fprintf(out, "claude_session_census_partial %d\n", value)
}

// sortedKeys returns a map's keys in sorted order.
func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
