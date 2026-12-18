// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package parknudge decides which watching sessions to nudge to park and exit.
//
// Ported from `scripts/park-nudge.py` (deleted), whose module docstring was the
// contract.
// The load-bearing rules are carried on the functions that implement them.
//
// WHAT IT SELECTS. A row is a candidate when its `watching_min` — the span from
// the first 🟡 WAITING closer of its CURRENT watching episode, published by
// `session-activity.py` — exceeds the park threshold. The comparison is strict:
// 15 min is inside the allowance, 16 is not.
//
// ⚠️ THE DURATION IS THE GATE, NOT THE BUCKET. `session-activity.py` awards the
// `watching` bucket only when a background shell is running, so a session parked
// on a clock or a `defer_date` with no shell reads `idle` — yet it still holds a
// spawn slot and an open 🟡 WAITING episode, and its `watching_min` keeps growing.
// An `idle` row is therefore a candidate whenever its `watching_min` is measurable
// AND its registry `status` reads `idle`. A `watching` row is always a candidate.
// A `working`, `light`, `gated` or `unclassified` row is never a candidate however
// long it has waited.
//
// ⚠️ THE DURATION IS NOT `quiet_min`. Transcript silence resets on every watcher
// re-arm; `watching_min` does not. The emitted line keeps the `quiet` field name
// for compatibility with the round's parser, but the number is the watching-state
// duration.
//
// SUPPRESSION: ONE NUDGE PER WATCHING EPISODE, keyed on the session id AND the
// episode's first-closer timestamp (`watching_since`), never on the duration.
package parknudge

import (
	"context"
	"regexp"
	"strings"
)

// Row is one session-activity reading row.
//
// WatchingMin is a pointer because the instrument can fail to measure it, and an
// unmeasured row must be skipped rather than read as 0. WatchingSince is a pointer
// for the same reason: a reading that carries no episode timestamp falls back to
// the duration comparison in SameEpisode.
type Row struct {
	Bucket        string  `json:"bucket"`
	SID           string  `json:"sid"`
	Name          string  `json:"name"`
	Status        string  `json:"status"`
	WatchingMin   *int    `json:"watching_min"`
	WatchingSince *string `json:"watching_since"`
	WaitsOn       string  `json:"waits_on"`
}

// LedgerEntry is one session's suppression record.
type LedgerEntry struct {
	Nudged    bool    `json:"nudged"`
	LastQuiet int     `json:"last_quiet"`
	Episode   *string `json:"episode"`
}

// Ledger maps a session id to its suppression record.
type Ledger map[string]LedgerEntry

// Nudge is one selected nudge.
type Nudge struct {
	SID      string
	Name     string
	QuietMin int
	Message  string
}

// ManagerRow records why a manager-tier row was withheld from a nudge.
//
// It exists so a round can say WHY a manager was skipped, not only that one was —
// the tier test is the fix, and an unobservable fix cannot be told from a reading
// that had nothing to draft.
type ManagerRow struct {
	SID  string `json:"sid"`
	Name string `json:"name"`
	Why  string `json:"why"`
}

// ParkEventRow records a row excluded by a registered future park event.
type ParkEventRow struct {
	SID     string `json:"sid"`
	Name    string `json:"name"`
	Recheck string `json:"recheck"`
}

// Stats is the per-reading tally the summary line renders.
type Stats struct {
	Watching      int
	Over          int
	Suppressed    int
	Within        int
	Manager       int
	ManagerRows   []ManagerRow
	StatusSkipped int
	Unanchored    int
	AnchorUnknown int
	ParkEvent     int
	ParkEventRows []ParkEventRow
}

// AnchorFunc resolves a session id to its anchored task name.
//
// It reports a FAILED search apart from an absent anchor: `(nil, err)` means the
// search errored and proves no absence, `(nil, nil)` means the session is
// genuinely unanchored. A failed search must never read as a fleet of unanchored
// sessions.
type AnchorFunc func(ctx context.Context, sid string) (*string, error)

// Tier is the manager-tier test's input.
//
// Sessions maps a session id to the manager slug it armed. Slugs is every armed
// cadence slug on disk. StateOf reads one candidate slug's liveness state — the
// `--state` backstop — and returns ok=false for an unreadable record, because an
// unreadable record is not an OK reading.
type Tier struct {
	Sessions map[string]string
	Slugs    map[string]struct{}
	StateOf  func(ctx context.Context, slug string) (state string, detail string, ok bool)
}

// Options carries everything the decision needs.
type Options struct {
	// LimitSeconds is the park threshold. It is 900 s, read from the one home that
	// owns it — never `pkg/sweepgate.ParkThreshold`, which is a DIFFERENT quantity
	// (`2 × interval`, default 1800 s) and would change the decision.
	LimitSeconds int
	// ExitScript is the `session-self-exit.py` path handed to the recipient.
	ExitScript string
	// ParkEventPath is the `park-event.py` marketplace path handed to the recipient.
	ParkEventPath string
	// Tier enables the manager-tier gate. A nil Tier disables it, which is only
	// correct for a caller that has already proved it is not looking at a manager.
	Tier *Tier
	// Anchor enables the anchor gate. A nil Anchor leaves the placeholder task name
	// in the text, which is only correct for a caller that resolved anchors itself.
	Anchor AnchorFunc
	// Parks maps a session id to its future recheck instant. Only a FUTURE recheck
	// parks a row; an expired one means the row is due and stays a candidate.
	Parks map[string]string
}

var nonSlugChars = regexp.MustCompile(`[^a-z0-9]+`)

// BaseSlug is the state slug's base transform — the same one the Go reader applies.
func BaseSlug(subject string) string {
	return strings.Trim(nonSlugChars.ReplaceAllString(strings.ToLower(subject), "-"), "-")
}

// candidateSuffixes are the manager-name spellings stripped to reach the subject.
var candidateSuffixes = []string{
	" Goal Manager",
	" Topic Manager",
	" goal manager",
	" topic manager",
	" Manager",
	" manager",
}

// candidateBranches is every branch a candidate slug is tried against.
var candidateBranches = []string{"goal", "topic", "fleet", "task"}

// CandidateSlugs returns every manager slug this session NAME could belong to.
//
// A goal manager's session name is `<subject> Goal Manager` (and `<subject> Manager`
// on a session opened before the rename), and its state slug is
// `<branch>--<base slug of subject>`. Both spellings are tried, against every
// branch, because the row carries no branch — the tier is a property of the
// subject, and a subject may be a goal, a topic or the fleet.
func CandidateSlugs(name string) []string {
	raw := strings.TrimSpace(name)
	if raw == "" {
		return nil
	}
	bases := []string{raw}
	for _, suffix := range candidateSuffixes {
		if !strings.HasSuffix(raw, suffix) {
			continue
		}
		base := strings.TrimSpace(raw[:len(raw)-len(suffix)])
		if base == "" || containsString(bases, base) {
			continue
		}
		bases = append(bases, base)
	}
	var out []string
	for _, base := range bases {
		// A name that slugifies to nothing (`!!!`) names no subject; without this
		// guard it would produce `goal--`, a slug no record can carry.
		if base == "" || BaseSlug(base) == "" {
			continue
		}
		for _, branch := range candidateBranches {
			slug := branch + "--" + BaseSlug(base)
			if !containsString(out, slug) {
				out = append(out, slug)
			}
		}
	}
	return out
}

// ManagerTier reports (isManager, why) for one reading row.
//
// ⚠️ **The order is the fix, not a detail.** A manager-tier session has no anchored
// task, so `park-event.py register` and `defer_date` have nothing to bind to — the
// worker park mechanism is inapplicable to it at all, and no `--state` value can
// make it applicable. `OK` is the NORMAL state of a healthy armed manager, so a
// guard that skipped only `SLEEPING` / `STOPPED` would still have nudged the common
// case. The tier test therefore runs first and settles the question on its own.
//
// Two tier signals, in the order of their strength:
//
//  1. This session id armed a manager cadence. `--arm` runs inside the manager's own
//     session, so `<slug>.session` is a positive, self-declared statement of tier —
//     the only one on disk.
//  2. This session's NAME is a manager subject. Covers a manager that armed before
//     the marker existed; its next arm writes one.
//
// Then the SECONDARY guard, for a row that still reaches the draft path: a name
// that resolves a candidate subject whose `--state` reads `OK` inside its bound is
// a manager even if both signals missed.
func ManagerTier(ctx context.Context, row Row, tier Tier) (bool, string) {
	if slug, ok := tier.Sessions[row.SID]; ok && slug != "" {
		return true, "armed as " + slug
	}
	candidates := CandidateSlugs(row.Name)
	for _, cand := range candidates {
		if _, ok := tier.Slugs[cand]; ok {
			return true, "manager subject " + cand
		}
	}
	if tier.StateOf == nil {
		return false, ""
	}
	for _, cand := range candidates {
		verdict, detail, ok := tier.StateOf(ctx, cand)
		if !ok { // an unreadable record is not an OK reading
			continue
		}
		// `WORKING` and `IDLE` are managers too: the exit a park nudge demands would
		// close the pane that is their only wake path.
		switch verdict {
		case "OK", "WORKING", "IDLE":
			return true, "--state " + verdict + " (" + cand + ": " + detail + ")"
		}
	}
	return false, ""
}

// SameEpisode reports whether this reading is the episode the ledger already nudged.
//
// Keyed on the episode's first-closer timestamp when the instrument publishes one:
// a round can MISS the boundary between two parks — the cadence is 15 minutes and
// rounds are routinely skipped — so a duration that merely failed to drop is not
// proof of the same episode. The duration comparison stays as the fallback for a
// reading that carries no `watching_since`.
func SameEpisode(prev LedgerEntry, row Row, quiet int) bool {
	if !prev.Nudged {
		return false
	}
	if row.WatchingSince != nil {
		if prev.Episode == nil {
			return false
		}
		return *prev.Episode == *row.WatchingSince
	}
	return quiet >= prev.LastQuiet
}

// Evaluate is the decision over one reading. It returns the nudges, the next
// ledger and the stats.
//
// The next ledger carries ONLY sessions seen in the candidate population
// (`watching` or `idle`) in this reading, so a session that left the population or
// the fleet loses its entry, and that loss is what lets a later re-entry be nudged
// again. A row the status, park-event or anchor gate withheld IS still in that
// population, so its entry is carried rather than dropped.
func Evaluate(ctx context.Context, rows []Row, ledger Ledger, opts Options) ([]Nudge, Ledger, Stats, error) {
	nudges := []Nudge{}
	next := Ledger{}
	stats := Stats{ManagerRows: []ManagerRow{}, ParkEventRows: []ParkEventRow{}}
	limitMin := opts.LimitSeconds / 60

	for _, row := range rows {
		// An `idle` row is a clock/defer park whose background shell is not running:
		// it still holds a spawn slot and an open 🟡 WAITING episode, and it is
		// exactly the population the old bucket gate skipped for hours.
		if row.Bucket != "watching" && row.Bucket != "idle" {
			continue
		}
		if row.Bucket == "watching" {
			stats.Watching++
		}
		if row.SID == "" {
			continue
		}
		prev, hadPrev := ledger[row.SID]

		// ⚠️ THE REGISTRY STATUS GATE. The `idle` BUCKET is not the registry's `idle`:
		// a `status: busy` row with no tool calls in its window falls through to
		// `idle`. A `watching` row is `shell` by construction, so the gate is on
		// `idle` only. The gate sits AFTER `prev` is read so the entry can be
		// carried, and BEFORE the duration check so a busy row never counts as a
		// candidate. Dropping the entry would break the one-nudge-per-episode
		// invariant, because the ledger is replaced wholesale.
		if row.Bucket == "idle" && row.Status != "idle" {
			stats.StatusSkipped++
			if hadPrev {
				next[row.SID] = prev
			}
			continue
		}

		// ⚠️ THE PARK-EVENT GATE, before the unmeasured-`watching_min` skip. A row
		// `park-event.py register` already parked has the wait bound to an anchored
		// task and a `defer_date` written; re-asking it to park is the defect. The
		// gate precedes the unmeasured skip so a row the instrument cannot measure
		// this round is still excluded by its park event rather than falling through.
		// An EXPIRED park event is not a park (the row is due), so it is absent from
		// Parks and stays a candidate.
		if opts.Parks != nil {
			if recheck, parked := opts.Parks[row.SID]; parked {
				stats.ParkEvent++
				stats.ParkEventRows = append(stats.ParkEventRows, ParkEventRow{
					SID: row.SID, Name: nameOrDash(row.Name), Recheck: recheck,
				})
				if hadPrev {
					next[row.SID] = prev
				}
				continue
			}
		}

		if row.WatchingMin == nil {
			// Not measurable this round. Carry the episode's ledger entry rather than
			// dropping it: dropping would re-arm suppression and re-nudge the same
			// park on the next reading that can measure it.
			if hadPrev {
				next[row.SID] = prev
			}
			continue
		}
		quiet := *row.WatchingMin
		nudged := SameEpisode(prev, row, quiet)

		if quiet*60 <= opts.LimitSeconds {
			stats.Within++
			next[row.SID] = LedgerEntry{Nudged: nudged, LastQuiet: quiet, Episode: row.WatchingSince}
			continue
		}
		stats.Over++

		// ⚠️ THE TIER GATE, checked before suppression so a manager is never even
		// recorded as nudged. A manager has no anchored task, so the park this nudge
		// asks for is inapplicable to it — and the exit it demands closes the pane,
		// which is a goal manager's entire wake path. A manager that is already
		// asleep cannot decline the nudge, so this has to be here.
		//
		// No ledger entry is written: it was never drafted, and leaving it out of
		// `next` keeps a later worker-tier reading of the same id from being
		// suppressed by an episode that never produced a nudge.
		if opts.Tier != nil {
			isManager, why := ManagerTier(ctx, row, *opts.Tier)
			if isManager {
				stats.Manager++
				stats.ManagerRows = append(stats.ManagerRows, ManagerRow{
					SID: row.SID, Name: nameOrDash(row.Name), Why: why,
				})
				continue
			}
		}

		if nudged {
			stats.Suppressed++
			next[row.SID] = LedgerEntry{Nudged: true, LastQuiet: quiet, Episode: row.WatchingSince}
			continue
		}

		// ⚠️ THE ANCHOR GATE, after suppression so an episode already nudged costs no
		// search. The park binds the wait to an ANCHORED TASK (`register --task`,
		// `defer_date`), so for a session no task claims it is inapplicable — the
		// same reasoning as the tier gate.
		taskName := "<your anchored task>"
		if opts.Anchor != nil {
			resolved, err := opts.Anchor(ctx, row.SID)
			if resolved == nil {
				if err != nil {
					// A failed search proves nothing about absence. Not nudged — the
					// text would carry no task — and counted apart, so an unreadable
					// vault never reads as a fleet of unanchored sessions. The prior
					// entry is carried so a later readable round does not re-nudge an
					// episode that was already nudged.
					stats.AnchorUnknown++
				} else {
					// The session may re-anchor inside this episode, and dropping the
					// entry would re-nudge it.
					stats.Unanchored++
				}
				if hadPrev {
					next[row.SID] = prev
				}
				continue
			}
			taskName = *resolved
		}

		nudges = append(nudges, Nudge{
			SID:      row.SID,
			Name:     nameOrDash(row.Name),
			QuietMin: quiet,
			Message:  NudgeText(row, quiet, limitMin, opts.ExitScript, opts.ParkEventPath, taskName),
		})
		next[row.SID] = LedgerEntry{Nudged: true, LastQuiet: quiet, Episode: row.WatchingSince}
	}
	return nudges, next, stats, nil
}

func nameOrDash(name string) string {
	if name == "" {
		return "-"
	}
	return name
}

func containsString(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}
