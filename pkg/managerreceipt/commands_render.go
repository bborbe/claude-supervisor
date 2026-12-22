// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerreceipt

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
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
	body, err := os.ReadFile(r.trackedReadPath(subject))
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
	path := r.payloadReadFile(topic, tier)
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
	path := r.payloadReadFile(topic, tier)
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
	prev := r.prevReadFile(topic, tier)
	if _, statErr := os.Stat(prev); statErr != nil {
		fmt.Fprintln(r.Out, "n/a (baseline)")
		return 0, nil
	}
	prevBody, prevErr := os.ReadFile(prev)
	payloadPath := r.payloadReadFile(topic, tier)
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

// transcriptTokensMarker is the substring a line must carry before it is
// decoded: a record without it cannot hold message.usage.output_tokens.
var transcriptTokensMarker = []byte("output_tokens")

// transcriptLineMax bounds one scanned line. The cap is only an upper bound —
// the scanner allocates as it grows — and a line over it ends the scan as
// unreadable, the same outcome a malformed line gets.
const transcriptLineMax = 256 << 20

// sumTranscriptFile sums output tokens in one transcript file, deduped by
// message id.
//
// ⚠️ **It streams the file and decodes only the lines that can carry usage.**
// Measured 2026-12-22 on v0.584.1: `manager-receipt --tokens` on a 94 MB
// transcript took 5.68 s real, 6.20 s user + 1.07 s sys, because every line of
// every file was loaded, string-copied and JSON-decoded before the window
// check. Now:
//   - a file whose mtime is before the window start is skipped: a record written
//     in the window moves the file's mtime past the window start;
//   - the file is read line by line instead of into one string;
//   - a line without `output_tokens` is skipped before any decode.
//
// The checks on a decoded line, their order and the dedupe are unchanged, so
// the total is the old code's total.
func (r *Runner) sumTranscriptFile(
	path string, started, ended float64, seen map[string]bool,
) int {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	if float64(info.ModTime().UnixNano())/1e9 < started {
		return 0
	}
	file, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer func() { _ = file.Close() }()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), transcriptLineMax)
	scanner.Split(splitTranscriptLines)
	total := 0
	for scanner.Scan() {
		line := scanner.Bytes()
		if !bytes.Contains(line, transcriptTokensMarker) {
			continue
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		decoded, decodeErr := decodeJSON(string(trimmed))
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

// splitTranscriptLines splits a transcript the way splitLines does: on '\n',
// '\r\n' and a lone '\r'. A trailing '\r' at the buffer edge waits for the next
// read so a '\r\n' split across reads stays one terminator.
func splitTranscriptLines(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	i := bytes.IndexAny(data, "\r\n")
	if i < 0 {
		if atEOF {
			return len(data), data, nil
		}
		return 0, nil, nil
	}
	if data[i] == '\n' {
		return i + 1, data[:i], nil
	}
	if i+1 < len(data) {
		if data[i+1] == '\n' {
			return i + 2, data[:i], nil
		}
		return i + 1, data[:i], nil
	}
	if !atEOF {
		return 0, nil, nil
	}
	return i + 1, data[:i], nil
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
	zoned := []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999-07:00",
	}
	for _, layout := range zoned {
		if parsed, err := time.Parse(layout, text); err == nil {
			return float64(parsed.UnixNano()) / 1e9, true
		}
	}
	naive := []string{
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
		"2006-01-02",
	}
	for _, layout := range naive {
		if parsed, err := time.ParseInLocation(layout, text, time.Local); err == nil {
			return float64(parsed.UnixNano()) / 1e9, true
		}
	}
	return 0, false
}
