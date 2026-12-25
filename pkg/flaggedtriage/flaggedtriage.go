// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package flaggedtriage gives every flagged task, goal and topic of the daemon's
// openable census exactly one verdict: is it running, is the thing it waits on
// verified, should it run, does it need the operator, or could that not be read.
//
// A triage pass that sweeps live sessions cannot see a flagged row whose session
// exited, and it trusts a `defer_date` whose reason is long gone. This reads the
// census instead and probes the wait itself: the blocker page, the pull request,
// the release, the attention card, the date.
//
// ⚠️ The check is READ-ONLY. It writes no page, posts no card and opens no session.
// `wake` is the only writer: it un-parks one row the check says should run, and
// leaves the opening to the daemon's flagged tick, where holds, the worker cap and
// flag provenance still refuse.
//
// ⚠️ A probe that failed is `could-not-verify`, never `reason-verified`.
package flaggedtriage

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/bborbe/errors"
	"github.com/bborbe/run"
	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/parkevent"
)

// Verdict is the one answer a flagged row gets.
type Verdict string

// The five verdicts.
const (
	// Running means the row's session is live and working.
	Running Verdict = "running"
	// ReasonVerified means the row's wait was read and still holds.
	ReasonVerified Verdict = "reason-verified"
	// ShouldRun means nothing readable keeps the row from running.
	ShouldRun Verdict = "should-run"
	// NeedsOperator means the row waits on a decision; Question carries it.
	NeedsOperator Verdict = "needs-operator"
	// CouldNotVerify means a probe failed or the wait is prose no probe decides.
	CouldNotVerify Verdict = "could-not-verify"
)

// Verdicts lists every verdict in render order.
var Verdicts = []Verdict{ShouldRun, NeedsOperator, CouldNotVerify, ReasonVerified, Running}

// Exit codes. A report that is not green still exits 0: `green` says so, and a
// non-zero exit is kept for "there is no report".
const (
	exitOK     = 0
	exitFailed = 1
	exitUsage  = 2
)

const (
	defaultProbeTimeout = 10 * time.Second
	defaultTotalTimeout = 55 * time.Second
	defaultConcurrency  = 8
)

// Key identifies one census row.
type Key struct {
	Vault string `json:"vault"`
	Kind  string `json:"kind"`
	Name  string `json:"name"`
}

// Row is one flagged row's verdict.
type Row struct {
	// Number addresses the row in `wake` and in the readers' answers, from 1.
	Number int `json:"row"`
	Key
	SessionID string `json:"session_id"`
	// SessionLive and SessionStatus are the registry's reading, "" when not live.
	SessionLive   bool    `json:"session_live"`
	SessionStatus string  `json:"session_status"`
	Verdict       Verdict `json:"verdict"`
	Reason        string  `json:"reason"`
	// Evidence names what was read and the value it had.
	Evidence []string `json:"evidence"`
	// Question is the operator's exact question; set on needs-operator only.
	Question string `json:"question,omitempty"`
	// CardID is the attention card that carries the question or the wait.
	CardID string `json:"card_id,omitempty"`
	// CardOpen says CardID is open, so the operator can already answer it.
	CardOpen bool `json:"card_open"`
	// CardKey is the dedup key for the card of a row that has no session.
	CardKey string `json:"card_key,omitempty"`
	// Brief is set on every row whose reason is "needs reading".
	Brief *Brief `json:"brief,omitempty"`
	// PageHash is the page the verdict was reached on, "" when none was read.
	PageHash string `json:"page_hash,omitempty"`
}

// FlagOff is a census row whose page no longer carries a true `flag`.
type FlagOff struct {
	Key
	// Flag is the page's value, "" when the field is absent.
	Flag string `json:"flag"`
}

// Census counts the rows the daemon served.
type Census struct {
	Rows int `json:"rows"`
	// Flagged counts the distinct keys with a `flag_set_by`. Each is either in the
	// report's rows or in FlagOff.
	Flagged    int `json:"flagged"`
	Unflagged  int `json:"unflagged"`
	Duplicates int `json:"duplicates"`
	// FlagOff rows are not flagged work: `flag_set_by` outlives the flag.
	FlagOff []FlagOff `json:"flag_off"`
}

// Report is the whole answer.
type Report struct {
	// CheckedAt is when the check started.
	CheckedAt   time.Time       `json:"checked_at"`
	Census      Census          `json:"census"`
	Counts      map[Verdict]int `json:"counts"`
	Green       bool            `json:"green"`
	GitHubCalls int64           `json:"github_calls"`
	Seconds     float64         `json:"seconds"`
	// BriefChars is the total size of every brief, in characters.
	BriefChars int   `json:"brief_chars"`
	Rows       []Row `json:"rows"`
}

// SessionState is what the registry and the transcript say about one session.
type SessionState struct {
	// Live says the registry lists the session under a living pid.
	Live bool
	// Status is the registry status: idle, busy, waiting or shell.
	Status string
	// StartedAt is when the session's process started, zero when unreadable.
	StartedAt time.Time
	// TranscriptAge is the time since the transcript was last written; it is only
	// a reading when TranscriptRead is true.
	TranscriptAge  time.Duration
	TranscriptRead bool
	// PendingCall is the tool call in flight, "" when none was read.
	PendingCall string
	// Ends is the live `⏰ Ends:` declaration, "" when there is none.
	Ends string
	// EndsFailed says the closer log is there but could not be read.
	EndsFailed bool
}

// Deps are the seams. A nil field uses the production reader, so a test sets
// every one it can reach.
type Deps struct {
	Now libtime.CurrentDateTimeGetter
	// Census returns the raw body of GET /api/1.0/openable.
	Census func(ctx context.Context) ([]byte, error)
	// Sessions reads the state of the given sessions in one snapshot.
	Sessions func(ctx context.Context, ids []string) (map[string]SessionState, error)
	// Page reads one page; found is false when the vault has no such page.
	Page func(ctx context.Context, key Key) (page pkg.VaultWaitPage, found bool, err error)
	// PullRequest reads one pull request's `gh pr view` fields.
	PullRequest func(ctx context.Context, repo string, number int) (map[string]any, error)
	// ReleaseTag returns the newest tag containing commit, "" when none does.
	ReleaseTag func(ctx context.Context, repo, commit string) (string, error)
	// Card reads one attention card; found is false for an unknown id.
	Card func(ctx context.Context, id string) (card map[string]any, found bool, err error)
	// OpenCards lists the open attention cards.
	OpenCards func(ctx context.Context) ([]map[string]any, error)
	// Held reports whether the operator holds a session, and the hold's reason. It
	// is called from one goroutine at a time.
	Held func(ctx context.Context, sessionID string) (reason string, held bool, err error)

	// Park is the park-watch store and the vault-cli runner. Only `wake` uses it.
	Park func(ctx context.Context) (*parkevent.Deps, error)
	// ReleasePark frees the row from the park its session's last closer declares.
	// Only `wake` uses it.
	ReleasePark func(ctx context.Context, sessionID string, now time.Time) error
	// Sleep waits between two polls of `wake`.
	Sleep func(ctx context.Context, d time.Duration) error

	ProbeTimeout time.Duration
	TotalTimeout time.Duration
	Concurrency  int
}

// withDefaults fills every unset seam with its production reader.
func (d Deps) withDefaults() Deps {
	if d.Now == nil {
		d.Now = libtime.NewCurrentDateTime()
	}
	if d.Census == nil {
		d.Census = readCensus
	}
	if d.Sessions == nil {
		d.Sessions = sessionReader(d.Now)
	}
	if d.Page == nil {
		d.Page = pageReader()
	}
	if d.PullRequest == nil {
		d.PullRequest = readPullRequest
	}
	if d.ReleaseTag == nil {
		d.ReleaseTag = readReleaseTag
	}
	if d.Card == nil {
		d.Card = readCard
	}
	if d.OpenCards == nil {
		d.OpenCards = readOpenCards
	}
	if d.Held == nil {
		d.Held = holdReader()
	}
	if d.Park == nil {
		d.Park = parkevent.DefaultDeps
	}
	if d.ReleasePark == nil {
		d.ReleasePark = releasePark
	}
	if d.Sleep == nil {
		d.Sleep = sleep
	}
	if d.ProbeTimeout <= 0 {
		d.ProbeTimeout = defaultProbeTimeout
	}
	if d.TotalTimeout <= 0 {
		d.TotalTimeout = defaultTotalTimeout
	}
	if d.Concurrency <= 0 {
		d.Concurrency = defaultConcurrency
	}
	return d
}

const usage = "usage: claude-wrapper flagged-triage [-h] [--json]\n" +
	"       claude-wrapper flagged-triage wake --check FILE --row N [--readings FILE]" +
	" [--outcomes FILE] [--timeout 180s]\n" +
	"       claude-wrapper flagged-triage report --check FILE [--readings FILE]" +
	" [--outcomes FILE] [--dry-run]\n"

// Run is the CLI entry point.
func Run(ctx context.Context, argv []string, stdout, stderr io.Writer, deps Deps) int {
	if len(argv) > 0 && argv[0] == "wake" {
		return runWake(ctx, argv[1:], stdout, stderr, deps)
	}
	if len(argv) > 0 && argv[0] == "report" {
		return runReport(ctx, argv[1:], stdout, stderr, deps)
	}
	asJSON := false
	for _, arg := range argv {
		switch arg {
		case "-h", "--help":
			_, _ = io.WriteString(stdout, usage+"\n"+
				"One verdict per flagged row of the daemon's openable census. Read-only.\n"+
				"Exit: 0 report printed (read `green`) · 1 no report · 2 usage.\n\n"+
				"wake re-checks one row of a check, records the reason on its page, clears its\n"+
				"park and waits for the daemon to open it. After a failure it continues.\n"+
				"Exit: 0 opened · 1 failed · 2 usage · 3 refused · 4 pending.\n\n"+
				"report counts every row of a check once. Read-only.\n"+
				"Exit: 0 green · 1 no report · 2 usage · 5 not green.\n")
			return exitOK
		case "--json":
			asJSON = true
		default:
			_, _ = fmt.Fprintf(stderr, "%sflagged-triage: unrecognized argument: %s\n", usage, arg)
			return exitUsage
		}
	}
	report, err := Triage(ctx, deps)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "flagged-triage: %v\n", err)
		return exitFailed
	}
	if err := render(stdout, report, asJSON); err != nil {
		_, _ = fmt.Fprintf(stderr, "flagged-triage: write report: %v\n", err)
		return exitFailed
	}
	return exitOK
}

// Triage reads the census and gives every flagged row its verdict.
func Triage(ctx context.Context, deps Deps) (*Report, error) {
	deps = deps.withDefaults()
	start := deps.Now.Now().Time()
	ctx, cancel := context.WithTimeout(ctx, deps.TotalTimeout)
	defer cancel()

	raw, err := deps.Census(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read openable census")
	}
	entries, census, err := parseCensus(ctx, raw)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "openable census is malformed")
	}

	eval := newEvaluator(ctx, deps, start, entries)
	results := make([]result, len(entries))
	slots := make(chan struct{}, deps.Concurrency)
	reads := make([]run.Func, len(entries))
	for i, entry := range entries {
		reads[i] = run.CatchPanic(func(ctx context.Context) error {
			slots <- struct{}{}
			defer func() { <-slots }()
			results[i] = eval.row(ctx, entry)
			return nil
		})
	}
	if err := run.All(ctx, reads...); err != nil {
		return nil, errors.Wrap(ctx, err, "read flagged rows")
	}

	rows := make([]Row, 0, len(results))
	briefChars := 0
	census.FlagOff = []FlagOff{}
	for _, res := range results {
		if res.flagOff != nil {
			census.FlagOff = append(census.FlagOff, *res.flagOff)
			continue
		}
		if res.row.Brief != nil {
			briefChars += res.row.Brief.size()
		}
		rows = append(rows, res.row)
	}
	report := &Report{
		CheckedAt:   start,
		Census:      census,
		Counts:      make(map[Verdict]int, len(Verdicts)),
		Green:       true,
		GitHubCalls: eval.probes.gitHubCalls.Load(),
		Seconds:     deps.Now.Now().Time().Sub(start).Seconds(),
		BriefChars:  briefChars,
		Rows:        rows,
	}
	for _, verdict := range Verdicts {
		report.Counts[verdict] = 0
	}
	for _, row := range rows {
		report.Counts[row.Verdict]++
		if !settled(row) {
			report.Green = false
		}
	}
	sort.SliceStable(report.Rows, func(i, j int) bool {
		return verdictRank(report.Rows[i].Verdict) < verdictRank(report.Rows[j].Verdict)
	})
	for i := range report.Rows {
		report.Rows[i].Number = i + 1
		if report.Rows[i].SessionID == "" {
			report.Rows[i].CardKey = report.Rows[i].cardKey()
		}
	}
	return report, nil
}

// settled reports whether a row leaves nothing for the caller to do. An operator
// question counts only once a card carries it.
func settled(row Row) bool {
	switch row.Verdict {
	case Running, ReasonVerified:
		return true
	case NeedsOperator:
		return row.CardOpen
	}
	return false
}

func verdictRank(verdict Verdict) int {
	for i, candidate := range Verdicts {
		if candidate == verdict {
			return i
		}
	}
	return len(Verdicts)
}

// parseCensus validates the body and returns the flagged rows, each key once.
//
// ⚠️ Every shape defect is an error. A row whose `flag_set_by` is missing would
// otherwise count as unflagged, and a renamed field would then empty the
// population while the run still read as clean.
func parseCensus(ctx context.Context, raw []byte) ([]pkg.OpenableEntry, Census, error) {
	var body struct {
		Rows []json.RawMessage `json:"rows"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, Census{}, errors.Wrap(ctx, err, "decode body")
	}
	if body.Rows == nil {
		return nil, Census{}, errors.New(ctx, "body has no rows list")
	}
	census := Census{Rows: len(body.Rows)}
	seen := make(map[Key]bool, len(body.Rows))
	entries := make([]pkg.OpenableEntry, 0, len(body.Rows))
	for i, rawRow := range body.Rows {
		var shape struct {
			FlagSetBy *string `json:"flag_set_by"`
		}
		var entry pkg.OpenableEntry
		if err := json.Unmarshal(rawRow, &shape); err != nil {
			return nil, Census{}, errors.Wrapf(ctx, err, "decode row %d", i)
		}
		if err := json.Unmarshal(rawRow, &entry); err != nil {
			return nil, Census{}, errors.Wrapf(ctx, err, "decode row %d", i)
		}
		if shape.FlagSetBy == nil {
			return nil, Census{}, errors.Errorf(ctx, "row %d has no flag_set_by", i)
		}
		if entry.Vault == "" || entry.Name == "" ||
			(entry.Kind != "task" && entry.Kind != "goal" && entry.Kind != "topic") {
			return nil, Census{}, errors.Errorf(ctx,
				"row %d has no usable key (vault %q, kind %q, name %q)",
				i, entry.Vault, entry.Kind, entry.Name)
		}
		if strings.TrimSpace(entry.FlagSetBy) == "" {
			census.Unflagged++
			continue
		}
		key := keyOf(entry)
		if seen[key] {
			census.Duplicates++
			continue
		}
		seen[key] = true
		census.Flagged++
		entries = append(entries, entry)
	}
	return entries, census, nil
}

func keyOf(entry pkg.OpenableEntry) Key {
	return Key{Vault: entry.Vault, Kind: entry.Kind, Name: entry.Name}
}

func render(out io.Writer, report *Report, asJSON bool) error {
	if asJSON {
		encoder := json.NewEncoder(out)
		encoder.SetEscapeHTML(false)
		encoder.SetIndent("", "  ")
		return encoder.Encode(report)
	}
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "VERDICT\tKIND\tSESSION\tNAME\tREASON")
	for _, row := range report.Rows {
		reason := row.Reason
		if row.Question != "" {
			reason += " — " + row.Question
		}
		_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", row.Verdict, row.Kind,
			clip(row.SessionID, 8), clip(oneLine(row.Name), 60), clip(oneLine(reason), 110))
	}
	if err := table.Flush(); err != nil {
		return err
	}
	counts := make([]string, 0, len(Verdicts))
	for _, verdict := range Verdicts {
		counts = append(counts, fmt.Sprintf("%s %d", verdict, report.Counts[verdict]))
	}
	_, err := fmt.Fprintf(out,
		"\n%d flagged of %d census rows (%d unflagged, not checked · %d duplicate · "+
			"%d with the flag off)\n%s\n"+
			"green: %t · GitHub calls: %d · briefs: %d chars · %.1fs\n",
		len(report.Rows), report.Census.Rows, report.Census.Unflagged,
		report.Census.Duplicates, len(report.Census.FlagOff), strings.Join(counts, " · "),
		report.Green, report.GitHubCalls, report.BriefChars, report.Seconds)
	return err
}

func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

func clip(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}
