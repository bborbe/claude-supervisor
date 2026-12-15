// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"context"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/fleetsessions"
)

// Header and Widths are the board's five columns and their character budget. Any
// further column or width bump breaches 119 columns; these widths ARE the budget.
var (
	Header = []string{"Session", "Bucket", "Vault task", "Unblocks", "Inactive"}
	Widths = []int{26, 16, 34, 18, 9}
)

// BucketIcon is the glyph each bucket renders.
var BucketIcon = map[Bucket]string{
	BucketRunning:    "🔄",
	BucketIdle:       "⏸️",
	BucketNeedsInput: "⌛",
	BucketProblem:    "⚠️",
}

// BuildRowsInput is everything BuildRows needs. Every input is passed in, so the
// bucket fixtures exercise it without a live fleet.
type BuildRowsInput struct {
	Registry        Registry
	GateIDs         map[string]bool
	StuckIDs        map[string]bool
	TaskTitles      map[string][]string
	Ages            map[string]*float64
	Grouping        *Grouping
	GateAttribution map[string]string
	TaskMeta        map[string]*TaskMeta
	PanelIDs        map[string]bool
	DeclaredWait    map[string]bool
	// CloserFromTranscript returns the closer text for a session, or "". nil is
	// treated as unavailable, which renders the "closer not readable" sentence.
	CloserFromTranscript func(sid string) string
	// HumanAge formats a duration in seconds. nil uses fleetsessions.HumanAge.
	HumanAge func(seconds float64) string
	// Now pins the clock for the defer comparison.
	Now time.Time
}

// BuildRows returns one row per registry entry, sorted by bucket precedence then
// label, plus the per-row detail lines.
func BuildRows(ctx context.Context, in BuildRowsInput) ([]Row, map[string]string) {
	humanAge := in.HumanAge
	if humanAge == nil {
		humanAge = fleetsessions.HumanAge
	}
	details := map[string]string{}
	rows := make([]Row, 0, len(in.Registry))
	for sid, rec := range in.Registry {
		row, detail := buildRow(ctx, sid, rec, in, humanAge)
		rows = append(rows, row)
		for k, v := range detail {
			details[k] = v
		}
	}
	sortRows(rows)
	return rows, details
}

func buildRow(ctx context.Context, sid string, rec RegistryEntry, in BuildRowsInput, humanAge func(float64) string) (Row, map[string]string) {
	bucket := Classify(rec.Status, sid, in.StuckIDs, in.GateIDs)
	age := in.Ages[sid]
	meta := in.TaskMeta[sid]
	unblocks := UnblocksFor(ctx, sid, age, meta, in.PanelIDs, in.DeclaredWait, in.Now)
	titles := in.TaskTitles[sid]
	label := renderLabel(rec.Name)
	role := in.Grouping.RoleOf(sid)
	taskTitle, taskCell := taskCells(titles)

	row := Row{
		SessionID:       sid,
		Bucket:          bucket,
		Label:           label,
		Role:            role,
		TaskTitle:       taskTitle,
		TaskTitleReason: string(TaskTitleReason(role, titles)),
		Subject:         in.Grouping.SubjectTitleOf(sid),
		Parent:          in.Grouping.ParentOf(sid),
		Age:             age,
		Unblocks:        string(unblocks),
		Cells: []string{
			label,
			BucketIcon[bucket] + " " + string(bucket),
			taskCell,
			string(unblocks),
			renderAge(age, humanAge),
		},
	}
	return row, detailFor(ctx, sid, in, bucket, unblocks, meta)
}

// renderAge renders the Inactive cell. An infinite age is "nothing was ever
// written" — not a duration, so it renders as absent rather than as `inf`.
func renderAge(age *float64, humanAge func(float64) string) string {
	if age == nil || math.IsInf(*age, 0) || math.IsNaN(*age) {
		return "—"
	}
	return humanAge(*age)
}

// renderLabel strips the registry glyph; a name rendered two ways across two
// readers of the same field is a defect waiting to be mistaken for a rename.
func renderLabel(name string) string {
	label := pkg.StripStatusGlyph(name)
	if label == "" {
		return "—"
	}
	return label
}

func taskCells(titles []string) (taskTitle, taskCell string) {
	if len(titles) == 0 {
		return "", "—"
	}
	return titles[0], titles[0]
}

// detailFor sets the row's detail line in priority order: a needs-input row
// reports its pane, an operator-keystroke row reports its closer, and an
// unparseable defer_date reports itself — never overwriting a more actionable
// detail already present.
func detailFor(ctx context.Context, sid string, in BuildRowsInput, bucket Bucket, unblocks Unblocks, meta *TaskMeta) map[string]string {
	detail := map[string]string{}
	if bucket == BucketNeedsInput {
		d := in.GateAttribution[sid]
		if d == "" {
			d = "no pane — gate for " + shortID(sid) + " carries no pane id in the attention store"
		}
		detail[sid] = d
	}
	// The two detail sets overlap: a session holding an open gate has also ended
	// its turn, so it can be needs-input and operator-keystroke at once. The gate
	// detail carries the pane, which is what the blocked-by-you list jumps to.
	if unblocks == UnblocksOperator {
		if _, exists := detail[sid]; !exists {
			detail[sid] = operatorDetail(in.CloserFromTranscript, sid)
		}
	}
	// An unparseable defer_date is the one case where the field says something and
	// the classification ignores it, so it reports itself rather than passing as a
	// plain nudge.
	if state, d := deferReading(ctx, meta, in.Now); state == pkg.DeferInvalid {
		if _, exists := detail[sid]; !exists {
			detail[sid] = "defer_date invalid: " + d + " — the row is classified as if it had no defer"
		}
	}
	return detail
}

func operatorDetail(closerFn func(string) string, sid string) string {
	closer := ""
	if closerFn != nil {
		closer = closerFn(sid)
	}
	if closer != "" {
		return "waiting on your keystroke: " + closer
	}
	return "waiting on your keystroke for " + shortID(sid) + " — closer not readable from the transcript"
}

func sortRows(rows []Row) {
	sort.SliceStable(rows, func(i, j int) bool {
		bi, bj := bucketIndex(rows[i].Bucket), bucketIndex(rows[j].Bucket)
		if bi != bj {
			return bi < bj
		}
		return strings.ToLower(rows[i].Label) < strings.ToLower(rows[j].Label)
	})
}

func bucketIndex(b Bucket) int {
	for i, v := range BucketOrder {
		if v == b {
			return i
		}
	}
	return len(BucketOrder)
}

func shortID(sid string) string {
	if len(sid) <= 8 {
		return sid
	}
	return sid[:8]
}

func deferReading(ctx context.Context, meta *TaskMeta, now time.Time) (pkg.DeferStatus, string) {
	if meta == nil || meta.DeferDate == "" {
		return pkg.DeferNone, ""
	}
	state, _, err := pkg.DeferState(ctx, meta.DeferDate, now)
	if err != nil {
		return state, err.Error()
	}
	return state, ""
}
