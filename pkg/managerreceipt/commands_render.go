// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerreceipt

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/boxtable"
)

// goalFrameHeader and widths are the goal tier's frame.
var (
	goalFrameHeader = []string{"Topic / Goal / Task", "Session", "Status", "Phase", "Met"}
	goalFrameWidths = []int{42, 10, 34, 9, 17}
)

// topicFrameHeader and widths are the topic tier's frame.
var (
	topicFrameHeader = []string{"Goal", "Status", "Phase", "Met", "Manager"}
	topicFrameWidths = []int{42, 20, 10, 9, 16}
)

// trackedNames reads the tracked set the round resolved, names only.
func (r *Runner) trackedNames(subject string) []string {
	body, err := os.ReadFile(r.trackedPath(subject))
	if err != nil {
		return []string{}
	}
	names := []string{}
	for _, line := range splitLines(string(body)) {
		if trimmed := stripSpace(line); trimmed != "" {
			names = append(names, trimmed)
		}
	}
	return names
}

// fallbackBox builds the full frame from the tracked set.
func (r *Runner) fallbackBox(subject, tier string, names []string) string {
	var header []string
	var widths []int
	var rows [][]string
	if tier == "topic" {
		header, widths = topicFrameHeader, topicFrameWidths
		for _, name := range names {
			rows = append(rows, []string{name, "—", "—", "—", "—"})
		}
	} else {
		header, widths = goalFrameHeader, goalFrameWidths
		rows = append(rows, []string{subject, "—", "—", "—", "—"})
		for _, name := range names {
			rows = append(rows, []string{"   " + name, "—", "—", "—", "—"})
		}
	}
	doc := boxtable.Doc{Header: header, Rows: rows, Widths: widths}
	return boxtable.Render(doc, false, nil, nil)
}

// renderCached prints the cached sweep payload with a fresh marker for this tick.
func (r *Runner) renderCached(
	ctx context.Context, topic, branch string, tier string,
) (int, error) {
	_ = ctx
	s, err := slug(ctx, topic, branch)
	if err != nil {
		return 1, err
	}
	path := r.payloadFile(topic, tier)
	stamp := time.Unix(int64(r.epoch()), 0).In(time.Local).Format("15:04")
	var body []string
	why := ""
	if content, readErr := os.ReadFile(path); readErr == nil {
		body = payloadBody(splitLines(string(content)))
		why = fmt.Sprintf("the cached payload for %s carries no box", s)
	} else {
		body = []string{}
		why = fmt.Sprintf("no cached table yet at %s", path)
	}
	if len(body) == 0 {
		names := r.trackedNames(topic)
		fmt.Fprintf(r.Out, "%s ✓ %s — sweep gated this tick, %s — %d row(s) from the tracked set, "+
			"statuses not read\n", stamp, topic, why, len(names))
		fmt.Fprintln(r.Out, r.fallbackBox(topic, tier, names))
		return 0, nil
	}
	fmt.Fprintf(r.Out, "%s ✓ %s — sweep gated this tick, table from cache\n", stamp, topic)
	for _, line := range body {
		fmt.Fprintln(r.Out, line)
	}
	return 0, nil
}

// snapshot copies the sweep payload to `<payload>.prev`.
func (r *Runner) snapshot(ctx context.Context, topic, branch, tier string) (int, error) {
	s, err := slug(ctx, topic, branch)
	if err != nil {
		return 1, err
	}
	path := r.payloadFile(topic, tier)
	body, readErr := os.ReadFile(path)
	if readErr != nil {
		fmt.Fprintf(r.Err, "no sweep payload to snapshot for %s: %s\n", s, pyOSError(readErr, path))
		return 0, nil
	}
	if err := r.writeAtomic(r.prevFile(topic, tier), string(body)); err != nil {
		return 1, err
	}
	fmt.Fprintf(r.Out, "snapshot %s\n", s)
	return 0, nil
}

// countMoved prints the moved-row count.
func (r *Runner) countMoved(ctx context.Context, topic, branch, tier string) (int, error) {
	s, err := slug(ctx, topic, branch)
	if err != nil {
		return 1, err
	}
	prev := r.prevFile(topic, tier)
	if _, statErr := os.Stat(prev); statErr != nil {
		fmt.Fprintln(r.Out, "n/a (baseline)")
		return 0, nil
	}
	prevBody, prevErr := os.ReadFile(prev)
	payloadPath := r.payloadFile(topic, tier)
	payloadBodyBytes, payloadErr := os.ReadFile(payloadPath)
	if prevErr != nil {
		fmt.Fprintf(r.Err, "cannot read the sweep payload for %s: %s\n", s, pyOSError(prevErr, prev))
		return 2, nil
	}
	if payloadErr != nil {
		fmt.Fprintf(r.Err, "cannot read the sweep payload for %s: %s\n",
			s, pyOSError(payloadErr, payloadPath))
		return 2, nil
	}
	before := sweepRows(string(prevBody))
	after := sweepRows(string(payloadBodyBytes))
	if before == nil || after == nil {
		fmt.Fprintf(r.Err, "cannot parse the sweep frame for %s: no Status/Phase/Met header — "+
			"refusing to report 0 moved\n", s)
		return 2, nil
	}
	moved := 0
	for goal, cells := range after {
		if previous, ok := before[goal]; ok && previous != cells {
			moved++
		}
	}
	fmt.Fprintln(r.Out, moved)
	return 0, nil
}

// spendTokens prints the completed previous round's output-token spend.
func (r *Runner) spendTokens(
	ctx context.Context, topic, branch, session string,
) (int, error) {
	_ = ctx
	s, err := slug(ctx, topic, branch)
	if err != nil {
		return 1, err
	}
	d := r.readReceipt(s)
	inProgress := truthy(d["round_started_at"])
	started, startedOK := asFloat(d["previous_round_started_at"])
	ended, endedOK := asFloat(d["previous_round_ended_at"])
	if !inProgress {
		fmt.Fprintf(r.Err, "no round in progress for %s — run --start first\n", s)
		return 2, nil
	}
	if !startedOK || !truthy(d["previous_round_started_at"]) {
		fmt.Fprintln(r.Out, "n/a (baseline)")
		return 0, nil
	}
	if !endedOK || !truthy(d["previous_round_ended_at"]) {
		fmt.Fprintf(r.Err, "no previous_round_ended_at for %s — cannot measure a round; the "+
			"receipt carries no round end to window to\n", s)
		return 2, nil
	}
	if session == "" {
		session = r.env("CLAUDE_CODE_SESSION_ID")
	}
	if session == "" {
		fmt.Fprintln(r.Err, "--tokens needs a session: pass --session or set $CLAUDE_CODE_SESSION_ID")
		return 2, nil
	}
	files := r.transcriptFiles(session)
	if len(files) == 0 {
		fmt.Fprintf(r.Err, "no transcript files for session %s — refusing to report 0 tokens\n", session)
		return 2, nil
	}
	seen := map[string]bool{}
	total := 0
	for _, path := range files {
		total += r.sumTranscriptFile(path, started, ended, seen)
	}
	fmt.Fprintln(r.Out, total)
	return 0, nil
}

// sumTranscriptFile sums output tokens in one transcript file, deduped by message id.
func (r *Runner) sumTranscriptFile(
	path string, started, ended float64, seen map[string]bool,
) int {
	body, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	total := 0
	for _, line := range splitLines(string(body)) {
		trimmed := stripSpace(line)
		if trimmed == "" {
			continue
		}
		decoded, decodeErr := decodeJSON(trimmed)
		if decodeErr != nil {
			continue
		}
		record := asMap(decoded)
		if record == nil {
			continue
		}
		ts, ok := recordEpoch(record)
		if !ok || ts < started || ts >= ended {
			continue
		}
		message := asMap(record["message"])
		if message == nil {
			continue
		}
		messageID := message["id"]
		key := pyStr(messageID)
		if !truthy(messageID) || seen[key] {
			continue
		}
		usage := asMap(message["usage"])
		if usage == nil {
			continue
		}
		out, ok := jsonIntStrict(usage["output_tokens"])
		if !ok {
			continue
		}
		seen[key] = true
		total += out
	}
	return total
}

// jsonIntStrict reports whether value is a JSON integer (not a float or bool).
func jsonIntStrict(value any) (int, bool) {
	number, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	text := number.String()
	if strings.ContainsAny(text, ".eE") {
		return 0, false
	}
	parsed, err := strconv.Atoi(text)
	if err != nil {
		return 0, false
	}
	return parsed, true
}

// recordEpoch parses a transcript record's timestamp.
func recordEpoch(record map[string]any) (float64, bool) {
	ts := record["timestamp"]
	if !truthy(ts) {
		return 0, false
	}
	text := strings.ReplaceAll(pyStr(ts), "Z", "+00:00")
	layouts := []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999999-07:00",
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, text); err == nil {
			return float64(parsed.UnixNano()) / 1e9, true
		}
		if parsed, err := time.ParseInLocation(layout, text, time.Local); err == nil {
			return float64(parsed.UnixNano()) / 1e9, true
		}
	}
	return 0, false
}

// filepathBase is a small helper kept for parity readability.
func filepathBase(path string) string {
	return filepath.Base(path)
}
