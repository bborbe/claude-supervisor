// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"time"
)

// Opened-recently — was this subject already opened inside the window? A faithful
// port of `scripts/opened-recently.py`.
//
// `/supervisor:open --flagged` has no memory between runs, so two commands minutes
// apart re-open the same rows. The spawn ledger already records every spawn, so the
// answer is a READ of it — never a second store.
//
// ⚠️ The ledger is a candidate list, not a liveness answer. A record reads
// `result: null, ended_at: null, status: running` whether its worker is alive or
// four hours dead. This answers "was it opened" and nothing else; liveness stays
// with `session-liveness.py`.
//
// ⚠️ An unreadable ledger is exit 2, never "not opened". Collapsing the two would
// let a failed read authorise a duplicate spawn — `{}` is a fact, nil is the
// absence of an answer.

// OpenedRecentlyDefaultWindowMinutes is the window when `--minutes` is omitted.
const OpenedRecentlyDefaultWindowMinutes = 60

// openedRecentlySuffix strips `uniqueTabName`'s ` (2)` collision suffix.
var openedRecentlySuffix = regexp.MustCompile(`\s+\(\d+\)$`)

// OpenedRecentlyHit is the newest ledger row that matches the subject.
type OpenedRecentlyHit struct {
	SessionID string
	SpawnedAt time.Time
	Row       SpawnLedgerRow
}

// OpenedRecentlySubject is the subject a session label names: the glyph and any
// uniqueness suffix gone. `⚙ <subject>` is what a tab spawn writes, and
// `uniqueTabName` suffixes `(2)` when the base name is taken, so neither a raw
// equality nor a prefix test matches a real row.
func OpenedRecentlySubject(name string) string {
	return openedRecentlySuffix.ReplaceAllString(StripStatusGlyph(name), "")
}

// ParseSpawnStamp parses a ledger `spawned_at` as an aware instant, or reports
// false when it is absent or unparseable. A timestamp without an offset is UTC,
// as in the Python.
func ParseSpawnStamp(value interface{}) (time.Time, bool) {
	text, ok := value.(string)
	if !ok || text == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02",
	} {
		if parsed, err := time.Parse(layout, text); err == nil {
			return parsed.UTC(), true
		}
	}
	return time.Time{}, false
}

// OpenedWithin returns the newest row whose label names subject and whose spawn
// falls inside window, measured from now.
//
// ⚠️ **A tie is broken by session id, not by map order.** The Python walked a dict,
// so two rows stamped at the same instant resolved by the order the endpoint listed
// them; a Go map has no order, and leaving the winner to it would name a different
// session on different runs. The smallest id wins, which is at least stable.
func OpenedWithin(
	ledger SpawnLedger,
	subject string,
	window time.Duration,
	now time.Time,
) (OpenedRecentlyHit, bool) {
	want := OpenedRecentlySubject(subject)
	if want == "" {
		return OpenedRecentlyHit{}, false
	}
	var best OpenedRecentlyHit
	found := false
	for sessionID, row := range ledger {
		if row == nil {
			continue
		}
		label, _ := row["label"].(string)
		if OpenedRecentlySubject(label) != want {
			continue
		}
		when, ok := ParseSpawnStamp(row["spawned_at"])
		if !ok || now.Sub(when) > window {
			continue
		}
		if !found || when.After(best.SpawnedAt) ||
			(when.Equal(best.SpawnedAt) && sessionID < best.SessionID) {
			best = OpenedRecentlyHit{SessionID: sessionID, SpawnedAt: when, Row: row}
			found = true
		}
	}
	return best, found
}

// OpenedRecentlyConfig is one invocation's arguments.
type OpenedRecentlyConfig struct {
	Subject  string
	Minutes  int
	Endpoint string
	// Now is the raw `--now` value; empty means the wall clock. Fixtures pin it.
	Now    string
	AsJSON bool
}

// RunOpenedRecently is the CLI: exit 0 opened, 1 not opened, 2 unreadable ledger or
// usage error.
func RunOpenedRecently(config OpenedRecentlyConfig, out, errOut io.Writer) int {
	if config.Subject == "" {
		fmt.Fprintln(errOut, "opened-recently: --subject is required")
		return 2
	}
	if config.Minutes <= 0 {
		fmt.Fprintln(errOut, "opened-recently: --minutes must be positive")
		return 2
	}
	now := time.Now().UTC()
	if config.Now != "" {
		parsed, ok := ParseSpawnStamp(config.Now)
		if !ok {
			fmt.Fprintln(errOut, "opened-recently: --now is not an ISO-8601 instant")
			return 2
		}
		now = parsed
	}

	ledger := ReadSpawnLedger(config.Endpoint, SpawnLedgerDefaultTimeout, errOut, nil)
	if ledger == nil {
		fmt.Fprintln(errOut, "opened-recently: the session ledger could not be read — "+
			"an unreadable ledger is not an empty one")
		return 2
	}

	hit, found := OpenedWithin(
		ledger, config.Subject, time.Duration(config.Minutes)*time.Minute, now)
	if !found {
		return 1
	}
	if config.AsJSON {
		return writeOpenedRecentlyJSON(hit, out, errOut)
	}
	fmt.Fprintf(out, "%s\t%s\t%s\n",
		FormatSpawnStamp(hit.SpawnedAt), hit.SessionID, pyLabel(hit.Row["label"]))
	return 0
}

// openedRecentlyJSON is the `--json` document, in Python's insertion order.
type openedRecentlyJSON struct {
	SessionID   string      `json:"session_id"`
	SpawnedAt   string      `json:"spawned_at"`
	Label       interface{} `json:"label"`
	Mode        interface{} `json:"mode"`
	ResumedFrom interface{} `json:"resumed_from"`
}

// writeOpenedRecentlyJSON emits the row as `json.dump(…, indent=2)` does.
func writeOpenedRecentlyJSON(hit OpenedRecentlyHit, out, errOut io.Writer) int {
	document := openedRecentlyJSON{
		SessionID:   hit.SessionID,
		SpawnedAt:   FormatSpawnStamp(hit.SpawnedAt),
		Label:       hit.Row["label"],
		Mode:        hit.Row["mode"],
		ResumedFrom: hit.Row["resumed_from"],
	}
	encoder := json.NewEncoder(out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(document); err != nil {
		fmt.Fprintf(errOut, "opened-recently: %v\n", err)
		return 2
	}
	return 0
}

// FormatSpawnStamp renders an instant the way Python's `datetime.isoformat()` does:
// a `+00:00` offset rather than `Z`, and six fractional digits when present.
func FormatSpawnStamp(when time.Time) string {
	utc := when.UTC()
	if utc.Nanosecond() != 0 {
		return utc.Format("2006-01-02T15:04:05.000000-07:00")
	}
	return utc.Format("2006-01-02T15:04:05-07:00")
}

// pyLabel renders a ledger field the way `"%s" % value` does: `None` for absent.
func pyLabel(value interface{}) string {
	if value == nil {
		return "None"
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}
