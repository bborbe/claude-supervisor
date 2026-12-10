// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"fmt"
	"io"
	"strconv"
	"time"
)

// Fail when a recent new-worker spawn was recorded without a mode decision, or when a
// `role: agent` row opened interactive. A faithful port of
// `scripts/check-spawn-ledger.py`.
//
// `mode_source` names which of four sources decided a worker's mode — `argument`, `env`,
// `config`, `default`. Only `argument` records that the spawn site *decided*: the other
// three are a fallback, and `config` in particular is what a site produces when it never
// passed the argument at all.
//
// ⚠️ The window is not optional. The wiring landed incrementally, so the ledger's history
// is mostly `config` rows: run over the whole ledger on 2026-09-25 it reported 241
// offenders, and a gate that fails on every historical row can never pass.
//
// ⚠️ Resume rows are excluded. A resume carries `resumed_from` and answers to the
// auto-resume gate, not to the mode decision.
//
// ⚠️ The second offence class (`role: agent` + `mode=interactive`, operator ruling
// 2026-11-12) is a different question: not whether the site decided, but whether the
// decision it made was the permitted one.

const (
	// CheckSpawnLedgerDecided is the only source that proves the site decided.
	CheckSpawnLedgerDecided = "argument"
	// CheckSpawnLedgerDefaultWindowHours covers a working day without judging history.
	CheckSpawnLedgerDefaultWindowHours = 24.0
	// CheckSpawnLedgerAgentRole and CheckSpawnLedgerForbiddenMode are the second class.
	CheckSpawnLedgerAgentRole     = "agent"
	CheckSpawnLedgerForbiddenMode = "interactive"
)

// CheckSpawnLedgerConfig is one invocation's arguments.
type CheckSpawnLedgerConfig struct {
	Endpoint   string
	SinceHours float64
	// Now is the raw `--now` value; empty means the wall clock. Fixtures pin it.
	Now string
}

// CheckSpawnLedgerRecord is one ledger row and the id it is keyed by.
type CheckSpawnLedgerRecord struct {
	SessionID string
	Row       SpawnLedgerRow
}

// RunCheckSpawnLedger is the CLI: 0 clean, 1 offences, 2 usage error.
func RunCheckSpawnLedger(config CheckSpawnLedgerConfig, out, errOut io.Writer) int {
	if config.SinceHours == 0 {
		config.SinceHours = CheckSpawnLedgerDefaultWindowHours
	}
	now := time.Now().UTC()
	if config.Now != "" {
		parsed, ok := ParseSpawnStamp(config.Now)
		if !ok {
			fmt.Fprintln(errOut, "check-spawn-ledger: --now is not an ISO-8601 instant")
			return 2
		}
		now = parsed
	}
	since := now.Add(-time.Duration(config.SinceHours * float64(time.Hour)))

	// ⚠️ An unreadable store yields nothing rather than failing, which the report renders
	// as "nothing to check" — the same answer a machine that has never spawned gives.
	ledger := ReadSpawnLedger(config.Endpoint, SpawnLedgerDefaultTimeout, errOut, nil)
	records := CheckSpawnLedgerRecords(ledger)

	inWindow := []CheckSpawnLedgerRecord{}
	for _, record := range records {
		if record.Row["resumed_from"] != nil && record.Row["resumed_from"] != "" {
			continue
		}
		at, ok := ParseSpawnStamp(record.Row["spawned_at"])
		if !ok || at.Before(since) {
			continue
		}
		inWindow = append(inWindow, record)
	}

	bad := CheckSpawnLedgerOffenders(records, since)
	badRole := CheckSpawnLedgerRoleModeOffenders(records, since)
	undated := 0
	for _, record := range records {
		if _, ok := ParseSpawnStamp(record.Row["spawned_at"]); !ok {
			undated++
		}
	}

	if len(bad) == 0 && len(badRole) == 0 {
		decided := 0
		agentRows := 0
		for _, record := range inWindow {
			if record.Row["mode_source"] == CheckSpawnLedgerDecided {
				decided++
			}
			if record.Row["role"] == CheckSpawnLedgerAgentRole {
				agentRows++
			}
		}
		fmt.Fprintf(out, "OK: %d records, %d new-worker spawn(s) in the last %sh, "+
			"%d with a decided mode, %d role=agent row(s) all headless\n",
			len(records), len(inWindow), formatHours(config.SinceHours), decided, agentRows)
		writeCheckSpawnLedgerNote(undated, out)
		return 0
	}

	if len(bad) > 0 {
		fmt.Fprintf(out, "FAIL: %d new-worker spawn(s) in the last %sh with no mode decision\n",
			len(bad), formatHours(config.SinceHours))
		for _, record := range bad {
			fmt.Fprintf(out, "  %s: mode=%s mode_source=%s label=%s\n",
				record.SessionID,
				pyValue(record.Row["mode"]),
				pyValue(record.Row["mode_source"]),
				pyReprValue(record.Row["label"]))
		}
		fmt.Fprint(out, "\nEach row above was spawned without an explicit `interactive=` "+
			"argument, so the fleet config decided and the record cannot say whether the "+
			"site was wired-and-bypassed or never wired at all.\n")
	}
	if len(badRole) > 0 {
		fmt.Fprintf(out, "FAIL: %d `role: agent` new-worker spawn(s) in the last %sh "+
			"opened interactive\n", len(badRole), formatHours(config.SinceHours))
		for _, record := range badRole {
			fmt.Fprintf(out, "  %s: role=%s mode=%s mode_source=%s label=%s\n",
				record.SessionID,
				pyValue(record.Row["role"]),
				pyValue(record.Row["mode"]),
				pyValue(record.Row["mode_source"]),
				pyReprValue(record.Row["label"]))
		}
		fmt.Fprint(out, "\nA `role: agent` row is headless always (operator ruling "+
			"2026-11-12) — only `human` and `manager` open as tabs. Each row above is a "+
			"spawn site that decided `interactive` for an agent, or a fleet config forcing it.\n")
	}
	writeCheckSpawnLedgerNote(undated, out)
	return 1
}

// CheckSpawnLedgerRecords returns the ledger's object rows, sorted by session id.
//
// ⚠️ The key is the ROW'S OWN `session_id` — never `agent_id`, a per-process counter that
// restarts at 0 on every reconnect.
func CheckSpawnLedgerRecords(ledger SpawnLedger) []CheckSpawnLedgerRecord {
	records := make([]CheckSpawnLedgerRecord, 0, len(ledger))
	for _, sessionID := range SortedSpawnLedgerKeys(ledger) {
		row := ledger[sessionID]
		if row == nil {
			continue
		}
		records = append(records, CheckSpawnLedgerRecord{SessionID: sessionID, Row: row})
	}
	return records
}

// CheckSpawnLedgerOffenders returns in-window new-worker rows whose mode was never decided.
//
// A record with no `resumed_from` is a new worker; one that has it is a resume. A missing
// `mode_source` is NOT an offence — a record written before the field existed says nothing
// about how it was decided.
func CheckSpawnLedgerOffenders(
	records []CheckSpawnLedgerRecord,
	since time.Time,
) []CheckSpawnLedgerRecord {
	offenders := []CheckSpawnLedgerRecord{}
	for _, record := range records {
		if isCheckSpawnLedgerResume(record) {
			continue
		}
		at, ok := ParseSpawnStamp(record.Row["spawned_at"])
		if !ok || at.Before(since) {
			continue
		}
		if record.Row["mode_source"] == "config" {
			offenders = append(offenders, record)
		}
	}
	return offenders
}

// CheckSpawnLedgerRoleModeOffenders returns in-window new-worker rows where a
// `role: agent` row opened interactive.
func CheckSpawnLedgerRoleModeOffenders(
	records []CheckSpawnLedgerRecord,
	since time.Time,
) []CheckSpawnLedgerRecord {
	offenders := []CheckSpawnLedgerRecord{}
	for _, record := range records {
		if isCheckSpawnLedgerResume(record) {
			continue
		}
		at, ok := ParseSpawnStamp(record.Row["spawned_at"])
		if !ok || at.Before(since) {
			continue
		}
		if record.Row["role"] == CheckSpawnLedgerAgentRole &&
			record.Row["mode"] == CheckSpawnLedgerForbiddenMode {
			offenders = append(offenders, record)
		}
	}
	return offenders
}

// isCheckSpawnLedgerResume reports whether the row carries a resume edge.
func isCheckSpawnLedgerResume(record CheckSpawnLedgerRecord) bool {
	value, present := record.Row["resumed_from"]
	if !present || value == nil {
		return false
	}
	if text, ok := value.(string); ok {
		return text != ""
	}
	return true
}

// writeCheckSpawnLedgerNote reports undated rows so they are never silently dropped.
func writeCheckSpawnLedgerNote(undated int, out io.Writer) {
	if undated > 0 {
		fmt.Fprintf(out, "note: %d record(s) carry no parseable spawned_at — "+
			"not dated, not judged\n", undated)
	}
}

// formatHours renders a window length the way Python's `:g` does.
func formatHours(hours float64) string {
	return strconv.FormatFloat(hours, 'g', -1, 64)
}

// pyValue renders a ledger field the way `"%s" % value` does: `None` for absent.
func pyValue(value interface{}) string {
	if value == nil {
		return "None"
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

// pyReprValue renders a ledger field the way `"{!r}"` does: `None`, or Python's repr.
func pyReprValue(value interface{}) string {
	if value == nil {
		return "None"
	}
	if text, ok := value.(string); ok {
		return PyRepr(text)
	}
	return fmt.Sprint(value)
}
