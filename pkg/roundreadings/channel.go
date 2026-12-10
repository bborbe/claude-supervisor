// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package roundreadings

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The permission channel's window, threshold and staleness bound.
//
// ⚠️ These are restated from `permission-channel.py`, which owns the rule. A second
// copy is a second place for the window to drift, and the drift would be silent —
// too short a window reads as "no aborts" rather than as an error.
const (
	// PermChannelWindowS is how far back the abort count looks, in seconds.
	PermChannelWindowS = 15 * 60
	// PermChannelMin is how many aborts inside that window make a channel dead.
	PermChannelMin = 3
	// PermChannelStaleS bounds how old a transcript may be before it is skipped.
	// Without it the carrier is a permanent false positive: the window is anchored
	// on the transcript's own last stamp, so an id from a session that died with
	// its last 15 minutes full of aborts keeps matching forever.
	PermChannelStaleS = 2 * PermChannelWindowS
	// PermFailureMark is the tool result's own text that marks a permission failure.
	PermFailureMark = "permission request failed"
	// streamClosedMark must accompany the failure mark: a different failure is not
	// a channel abort.
	streamClosedMark = "Stream closed"
)

// The tail reader's chunking.
const (
	tailChunk    = 400_000
	tailMaxBytes = 8_000_000
)

// ChannelAborts counts the `Stream closed` aborts inside the tail's last `window`
// seconds.
//
// A WINDOWED reading, and the point is that it does NOT reset on a success:
// clearing is by AGEING OUT, never by a success. Three aborts inside 15 minutes is
// a channel that cannot be trusted to carry an approval, and a fourth tool that
// happened to run proves only that one tool ran.
//
// Returns 0 when the tail carries no parseable timestamp: an undated tail cannot
// establish recency, and firing on one would mark every transcript whose clock
// field this reader failed to parse.
//
// ⚠️ The anchor is the tail's LAST record, never its last abort. Anchoring on the
// aborts themselves would make the window self-referential: three aborts an hour
// ago would always sit inside "the last 15 minutes of abort time" and the cause
// would never clear.
func ChannelAborts(tail string, window float64) int {
	if tail == "" {
		return 0
	}
	if window <= 0 {
		window = PermChannelWindowS
	}

	aborts := make([]float64, 0, 8)
	stamps := make([]float64, 0, 8)
	for _, line := range strings.Split(tail, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var record map[string]interface{}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			continue
		}
		ts, ok := ISOTimestamp(record["timestamp"])
		if !ok {
			continue
		}
		stamps = append(stamps, ts)
		if isChannelAbort(record) {
			aborts = append(aborts, ts)
		}
	}
	if len(stamps) == 0 {
		return 0
	}

	anchor := stamps[0]
	for _, stamp := range stamps[1:] {
		if stamp > anchor {
			anchor = stamp
		}
	}
	count := 0
	for _, abort := range aborts {
		if abort >= anchor-window {
			count++
		}
	}
	return count
}

// isChannelAbort reports whether one record carries a `Stream closed` permission
// failure. A different failure text is not a channel abort.
func isChannelAbort(record map[string]interface{}) bool {
	message, _ := record["message"].(map[string]interface{})
	content, ok := message["content"].([]interface{})
	if !ok {
		return false
	}
	for _, raw := range content {
		block, ok := raw.(map[string]interface{})
		if !ok || asString(block["type"]) != "tool_result" {
			continue
		}
		if !isTruthy(block["is_error"]) {
			continue
		}
		text := asString(block["content"])
		if strings.Contains(text, PermFailureMark) && strings.Contains(text, streamClosedMark) {
			return true
		}
	}
	return false
}

// ReadRecentTail returns the transcript tail spanning at least `windowS` of its OWN
// record time, or false when the file cannot be read.
//
// ⚠️ A fixed byte window is the wrong unit here, and the loss is measured: on an
// 11.5 MB session the aborts sat around the middle of the file while a 400 KB tail
// reached only the last 28 tool results — every abort was outside it, the count read
// ZERO, and the session read healthy while its writes were aborting. A byte window
// is a proxy for recency that fails in exactly the sessions worth watching.
//
// So this walks BACKWARD in chunks and stops once the collected text spans `windowS`
// of transcript time, or the file start, or the byte cap.
func ReadRecentTail(path string, windowS float64) (string, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return "", false
	}
	if windowS <= 0 {
		windowS = PermChannelWindowS
	}

	file, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer func() { _ = file.Close() }()

	size := info.Size()
	end := size
	chunks := make([][]byte, 0, 8)
	for end > 0 && (size-end) < tailMaxBytes {
		start := end - tailChunk
		if start < 0 {
			start = 0
		}
		buffer := make([]byte, end-start)
		if _, err := file.ReadAt(buffer, start); err != nil && !errors.Is(err, io.EOF) {
			return "", false
		}
		chunks = append(chunks, buffer)
		end = start

		if spansWindow(joinChunks(chunks), windowS) {
			break
		}
	}
	return joinChunks(chunks), true
}

// joinChunks renders the collected chunks oldest-first as text.
//
// ⚠️ The chunks are CONTIGUOUS byte ranges of one file, so they are concatenated
// verbatim. A separator here would insert a byte the file does not contain: a JSON
// record straddling a chunk boundary is then split into two lines that both fail to
// parse, and an abort inside it is silently dropped — an undercount that reads a dead
// channel as healthy. Only the window's first line may be partial, and a partial line
// is correctly ignored because it does not parse.
func joinChunks(chunks [][]byte) string {
	total := 0
	for _, chunk := range chunks {
		total += len(chunk)
	}
	buffer := make([]byte, 0, total)
	for index := len(chunks) - 1; index >= 0; index-- {
		buffer = append(buffer, chunks[index]...)
	}
	return strings.ToValidUTF8(string(buffer), "�")
}

// spansWindow reports whether the text's timestamps span at least `windowS`.
func spansWindow(text string, windowS float64) bool {
	stamps := make([]float64, 0, 16)
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var record map[string]interface{}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			continue
		}
		if ts, ok := ISOTimestamp(record["timestamp"]); ok {
			stamps = append(stamps, ts)
		}
	}
	if len(stamps) == 0 {
		return false
	}
	low, high := stamps[0], stamps[0]
	for _, stamp := range stamps[1:] {
		if stamp < low {
			low = stamp
		}
		if stamp > high {
			high = stamp
		}
	}
	return high-low >= windowS
}

// PermissionChannelSid returns the first session id whose permission channel is
// dead.
//
// A row carries every id it ever ran under, so all of them are read — but only
// those whose transcript is still FRESH, for the reason PermChannelStaleS records.
func PermissionChannelSid(
	sessionIDs []string,
	projectsDir string,
	now float64,
) (string, bool) {
	for _, sessionID := range sessionIDs {
		if !isSafeSessionID(sessionID) {
			continue
		}
		path, ok := newestChannelTranscript(projectsDir, sessionID)
		if !ok {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		if now-float64(info.ModTime().Unix()) > float64(PermChannelStaleS) {
			continue
		}
		tail, ok := ReadRecentTail(path, float64(PermChannelWindowS))
		if !ok {
			continue
		}
		if ChannelAborts(tail, float64(PermChannelWindowS)) >= PermChannelMin {
			return sessionID, true
		}
	}
	return "", false
}

// newestChannelTranscript picks the newest `<sid>*.jsonl` across projects.
func newestChannelTranscript(projectsDir, sessionID string) (string, bool) {
	hits, err := filepath.Glob(filepath.Join(projectsDir, "*", sessionID+"*.jsonl"))
	if err != nil || len(hits) == 0 {
		return "", false
	}
	newest, newestMod := "", time.Time{}
	for _, hit := range hits {
		info, err := os.Stat(hit)
		if err != nil {
			continue
		}
		if newest == "" || info.ModTime().After(newestMod) {
			newest, newestMod = hit, info.ModTime()
		}
	}
	return newest, newest != ""
}
