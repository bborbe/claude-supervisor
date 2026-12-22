// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package jump

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
	"github.com/bborbe/claude-supervisor/pkg/transcriptage"
	"github.com/bborbe/claude-supervisor/pkg/wnmsurface"
)

func readFile(path string) ([]byte, error) {
	return os.ReadFile(path) //nolint:gosec // caller-supplied session/state path
}

func truncRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) > n {
		return string(runes[:n])
	}
	return s
}

func padLeftRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) >= n {
		return s
	}
	return strings.Repeat(" ", n-len(runes)) + s
}

func padRightRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) >= n {
		return s
	}
	return s + strings.Repeat(" ", n-len(runes))
}

// formatG renders a float the way Python's `:g` does for the cooldown value.
func formatG(v float64) string {
	return strconv.FormatFloat(v, 'g', -1, 64)
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// pyBasename is os.path.basename: "" for an empty path, the trailing component
// after the last slash otherwise.
func pyBasename(path string) string {
	if path == "" {
		return ""
	}
	trimmed := strings.TrimRight(path, "/")
	if trimmed == "" {
		return ""
	}
	if idx := strings.LastIndex(trimmed, "/"); idx >= 0 {
		return trimmed[idx+1:]
	}
	return trimmed
}

func defaultLiveSessionIDs(sessionsDir string) (map[string]struct{}, bool) {
	entries, ok := sessionidentity.NewRegistry(sessionsDir).Read()
	if !ok {
		return nil, false
	}
	out := make(map[string]struct{}, len(entries))
	for sid := range entries {
		out[sid] = struct{}{}
	}
	return out, true
}

// transcriptAgeDuration reads the session's transcript age in the duration unit
// wnmsurface.QuietSessionIDs compares against its window. An absent transcript is
// the maximal stale reading (the Python's float("inf")). The reader is shared
// across calls so its directory listing and per-id ages are memoised — building a
// fresh reader per record re-globs every project dir per record.
func transcriptAgeDuration(reader *transcriptage.Reader, sessionID string) time.Duration {
	age, _ := reader.Age(sessionID)
	if math.IsInf(age, 0) || math.IsNaN(age) || age >= float64(math.MaxInt64)/float64(time.Second) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(age * float64(time.Second))
}

// defaultPostedCloser is who-needs-me's `posted_closer(session_id)`: the closer
// this session already posted a card for, or "".
func defaultPostedCloser(stateDir, sessionID string, nowFn func() time.Time) string {
	if sessionID == "" {
		return ""
	}
	raw, err := readFile(filepath.Join(stateDir, sessionID+".posted.json"))
	if err != nil {
		return ""
	}
	var rec map[string]any
	if err := json.Unmarshal(raw, &rec); err != nil || rec == nil {
		return ""
	}
	tsRaw, ok := rec["ts"].(float64)
	if !ok {
		// The Python's float(rec.get("ts") or 0) accepts a numeric string too.
		if s, isString := rec["ts"].(string); isString {
			parsed, err := strconv.ParseFloat(s, 64)
			if err != nil {
				return ""
			}
			tsRaw = parsed
		} else if rec["ts"] == nil {
			tsRaw = 0
		} else {
			return ""
		}
	}
	now := float64(nowFn().Unix())
	if math.IsNaN(tsRaw) || math.IsInf(tsRaw, 0) || tsRaw > now+60 || now-tsRaw > postedCloserTTL() {
		return ""
	}
	closer, ok := rec["closer"].(string)
	if !ok {
		return ""
	}
	return wnmsurface.NormalizeCloser(closer)
}

func postedCloserTTL() float64 {
	ttl := 6 * 3600.0
	if raw := os.Getenv("ATTENTION_POSTED_CLOSER_TTL"); raw != "" {
		if v, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0 {
			ttl = v
		}
	}
	return ttl
}
