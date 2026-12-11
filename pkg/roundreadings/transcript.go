// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package roundreadings

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DenialTTL is a ceiling on a declaration nothing else expires: a worker that
// never came back to remove its marker stops blocking after this.
const DenialTTL = 30 * 60

// ISOTimestamp reads an ISO-8601 transcript timestamp as epoch seconds.
//
// The harness writes RFC3339 with a `Z`, so that is what this accepts; anything
// else reports "unparseable" rather than being guessed at, because a guessed
// timestamp would silently move a `since` comparison.
func ISOTimestamp(value interface{}) (float64, bool) {
	text, ok := value.(string)
	if !ok || text == "" {
		return 0, false
	}
	parsed, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return 0, false
	}
	return float64(parsed.UnixNano()) / 1e9, true
}

// LaterSuccess reports whether `tool` succeeded in `sid` after `sinceTS`. The
// second return is false when the answer is UNREADABLE.
//
// The transcript carries the two halves in separate records: a `tool_result`
// block names only `tool_use_id`, and the tool's *name* lives on the paired
// `tool_use` block. So the two are joined here — a result attributed to no known
// tool cannot clear anything.
//
// Success is `is_error` absent or false: the harness omits the key on success
// rather than writing `false`.
//
// ⚠️ Unreadable is never a reason to clear. A transcript that could not be opened,
// or that does not exist, leaves the denial marker in force — the same
// three-valued discipline the rest of the readings follow.
func LaterSuccess(sessionID, tool string, sinceTS float64, projectsDir string) (bool, bool) {
	// `sessionID` reaches a glob pattern and a path join from task-file state, so a
	// value carrying a separator could address another session's transcript.
	if !isSafeSessionID(sessionID) {
		return false, false
	}
	path, found := newestTranscript(projectsDir, sessionID)
	if !found {
		return false, false
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return false, false
	}
	return scanTranscript(body, tool, sinceTS)
}

// newestTranscript picks the most recently modified transcript for one session.
// A session id can match several projects, and the newest is the live one.
func newestTranscript(projectsDir, sessionID string) (string, bool) {
	hits, err := filepath.Glob(filepath.Join(projectsDir, "*", sessionID+".jsonl"))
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

// scanTranscript joins each `tool_result` to the `tool_use` that named its tool,
// returning (succeeded, readable).
func scanTranscript(body []byte, tool string, sinceTS float64) (bool, bool) {
	names := map[string]string{}
	for _, line := range strings.Split(string(body), "\n") {
		if !strings.Contains(line, `"tool_result"`) && !strings.Contains(line, `"tool_use"`) {
			continue
		}
		var record map[string]interface{}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			continue
		}
		message, _ := record["message"].(map[string]interface{})
		content, _ := message["content"].([]interface{})
		for _, raw := range content {
			block, ok := raw.(map[string]interface{})
			if !ok {
				continue
			}
			switch asString(block["type"]) {
			case "tool_use":
				names[asString(block["id"])] = asString(block["name"])
			case "tool_result":
				if blockSucceeded(block, names, tool, record, sinceTS) {
					return true, true
				}
			}
		}
	}
	return false, true
}

// blockSucceeded reports whether one `tool_result` block is a success of `tool`
// recorded after `sinceTS`. A result attributed to no known tool cannot clear
// anything, and `is_error` set means the gate was not passed.
func blockSucceeded(
	block map[string]interface{},
	names map[string]string,
	tool string,
	record map[string]interface{},
	sinceTS float64,
) bool {
	if isTruthy(block["is_error"]) {
		return false
	}
	if names[asString(block["tool_use_id"])] != tool {
		return false
	}
	ts, ok := ISOTimestamp(record["timestamp"])
	return ok && ts > sinceTS
}

// DenialStillBlocks reports whether the declared denial is still a live block.
//
// Two independent reasons it is not: the same tool later SUCCEEDED (the worker got
// past the gate, so the declaration is about a block that has ended), or the marker
// is older than DenialTTL (the worker never came back to remove it).
//
// ⚠️ The comparison is on the tool NAME: a success of a different tool says
// nothing about this gate, and clearing on one would un-stick a worker that is
// still blocked. Everything that cannot be established keeps the denial in force —
// a missing timestamp, a marker with no tool, a transcript that could not be read.
// That is the fail-safe direction: the cost of a stale `denied` is a nudge, the
// cost of a wrong `none` is a blocked worker nobody looks at.
func DenialStillBlocks(
	sessionID string,
	record map[string]interface{},
	attentionDir string,
	now float64,
	projectsDir string,
) bool {
	ts, ok := MarkerTS(record, attentionDir, sessionID)
	if !ok {
		return true
	}
	if now-ts > float64(DenialTTL) {
		return false
	}
	tool := asString(record["tool"])
	if tool == "" {
		return true
	}
	success, _ := LaterSuccess(sessionID, tool, ts, projectsDir)
	return !success
}

// TranscriptAgeFunc answers one session's transcript age in seconds.
//
// `+Inf` is the "no transcript" the rest of the package reads, never a
// measurement: it is what `FreshestTranscriptAge` skips, so an unreadable session
// cannot drag a row's age to zero and make a dead session look fresh.
func TranscriptAgeFunc(projectsDir string, now float64) func(string) float64 {
	return func(sessionID string) float64 {
		path, found := newestTranscript(projectsDir, sessionID)
		if !found {
			return math.Inf(1)
		}
		info, err := os.Stat(path)
		if err != nil {
			return math.Inf(1)
		}
		return now - float64(info.ModTime().UnixNano())/1e9
	}
}

// FreshestTranscriptAge returns the smallest transcript age across a row's
// sessions. The second return is false when none is readable.
//
// `+Inf` is the caller's "no transcript", not a measurement, so it never wins the
// comparison — a row with no readable transcript keeps its task-file reading.
func FreshestTranscriptAge(
	sessionIDs []string,
	transcriptAge func(string) float64,
) (float64, bool) {
	if transcriptAge == nil {
		return 0, false
	}
	freshest := math.Inf(1)
	for _, sessionID := range sessionIDs {
		age := transcriptAge(sessionID)
		if math.IsInf(age, 1) {
			continue
		}
		freshest = math.Min(freshest, age)
	}
	if math.IsInf(freshest, 1) {
		return 0, false
	}
	return freshest, true
}

// isTruthy reads a JSON flag: `true` and a non-zero number are set, everything
// else is not. Python tested the value's truthiness the same way.
func isTruthy(value interface{}) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		// Python's truthiness: a non-empty string is set.
		return typed != ""
	default:
		number, ok := asNumber(value)
		return ok && number != 0
	}
}
