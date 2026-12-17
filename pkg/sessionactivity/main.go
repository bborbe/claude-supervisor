// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionactivity

import (
	"context"
	stderrors "errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// RenderJSON renders the activity reading as Python's `json.dumps(payload,
// indent=1)` does: fixed key order, one-space indent, ASCII-escaped strings.
func RenderJSON(r Result) []byte {
	var b strings.Builder
	b.WriteString("{\n")
	fmt.Fprintf(&b, " \"window_min\": %d,\n", r.WindowMin)
	fmt.Fprintf(&b, " \"live\": %d,\n", len(r.Sessions))
	b.WriteString(" \"counts\": {")
	for i, bucket := range bucketOrder {
		if i == 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "  %s: %d", pyQuote(bucket), r.Counts[bucket])
		if i < len(bucketOrder)-1 {
			b.WriteString(",")
		}
		b.WriteString("\n")
	}
	b.WriteString(" },\n")
	fmt.Fprintf(&b, " \"idle_total\": %d,\n", r.IdleTotal)
	fmt.Fprintf(&b, " \"idle_excluding_test_sessions\": %d,\n", r.IdleExcludingTestSessions)
	b.WriteString(" \"test_session_rule\": {\n")
	if len(TestSessionPrefixes) == 0 {
		b.WriteString("  \"prefixes\": [],\n")
	} else {
		b.WriteString("  \"prefixes\": [\n")
		for i, prefix := range TestSessionPrefixes {
			b.WriteString("   ")
			b.WriteString(pyQuote(prefix))
			if i < len(TestSessionPrefixes)-1 {
				b.WriteString(",")
			}
			b.WriteString("\n")
		}
		b.WriteString("  ],\n")
	}
	fmt.Fprintf(&b, "  \"pattern\": %s\n", pyQuote(TestSessionNamePattern))
	b.WriteString(" },\n")
	fmt.Fprintf(&b, " \"out_tokens\": %d,\n", r.OutTokens)
	if len(r.Sessions) == 0 {
		b.WriteString(" \"sessions\": []\n")
	} else {
		b.WriteString(" \"sessions\": [\n")
		for i, row := range r.Sessions {
			b.WriteString("  {\n")
			writeJSONField(&b, "sid", pyQuote(row.SID))
			writeJSONField(&b, "name", pyQuote(row.Name))
			writeJSONField(&b, "status", pyQuote(row.Status))
			writeJSONField(&b, "bucket", pyQuote(row.Bucket))
			writeJSONField(&b, "calls", strconv.Itoa(row.Calls))
			writeJSONField(&b, "out_tok", strconv.Itoa(row.OutTok))
			writeJSONField(&b, "quiet_min", intPtrJSON(row.QuietMin))
			writeJSONField(&b, "watching_min", intPtrJSON(row.WatchingMin))
			writeJSONField(&b, "watching_since", strPtrJSON(row.WatchingSince))
			writeJSONField(&b, "waits_on", strPtrJSON(row.WaitsOn))
			fmt.Fprintf(&b, "   \"test_session\": %t\n", row.TestSession)
			b.WriteString("  }")
			if i < len(r.Sessions)-1 {
				b.WriteString(",")
			}
			b.WriteString("\n")
		}
		b.WriteString(" ]\n")
	}
	b.WriteString("}")
	return []byte(b.String())
}

// writeJSONField writes one three-space-indented row field followed by a comma
// and newline.
func writeJSONField(b *strings.Builder, key, value string) {
	fmt.Fprintf(b, "   %s: %s,\n", pyQuote(key), value)
}

// intPtrJSON renders an optional integer as Python's json.dumps would.
func intPtrJSON(value *int) string {
	if value == nil {
		return "null"
	}
	return strconv.Itoa(*value)
}

// strPtrJSON renders an optional string as Python's json.dumps would.
func strPtrJSON(value *string) string {
	if value == nil {
		return "null"
	}
	return pyQuote(*value)
}

// RenderText renders the human table: one summary line, the idle-census line,
// then one row per session.
func RenderText(r Result) []byte {
	var b strings.Builder
	counts := make([]string, 0, len(bucketOrder))
	for _, bucket := range bucketOrder {
		if r.Counts[bucket] != 0 {
			counts = append(counts, fmt.Sprintf("%d %s", r.Counts[bucket], bucket))
		}
	}
	rate := 0.0
	if r.WindowMin > 0 {
		rate = float64(r.OutTokens) / float64(r.WindowMin*60)
	}
	fmt.Fprintf(&b, "session activity (%dm): %d live · %s · %d output tokens (%.0f tok/s)\n",
		r.WindowMin, len(r.Sessions), strings.Join(counts, " · "), r.OutTokens, rate)
	fmt.Fprintf(&b, "idle census: %d total · %d excluding test-harness sessions (%s; %s)\n",
		r.IdleTotal, r.IdleExcludingTestSessions,
		strings.Join(TestSessionPrefixes, ", "), TestSessionNamePattern)
	for _, row := range r.Sessions {
		tail := ""
		if row.WaitsOn != nil {
			tail = "  ← " + *row.WaitsOn
		}
		watch := "-"
		if row.WatchingMin != nil {
			watch = strconv.Itoa(*row.WatchingMin) + "m"
		}
		quiet := "None"
		if row.QuietMin != nil {
			quiet = strconv.Itoa(*row.QuietMin)
		}
		fmt.Fprintf(&b, "  %s %4d calls %7d tok quiet %4sm watch %5s  %s %s%s\n",
			padRight(row.Bucket, 8), row.Calls, row.OutTok, quiet, watch,
			padRight(row.Status, 7), row.Name, tail)
	}
	return []byte(b.String())
}

// padRight left-justifies s to width, as Python's `{s:width}` does.
func padRight(s string, width int) string {
	runes := []rune(s)
	if len(runes) >= width {
		return s
	}
	return s + strings.Repeat(" ", width-len(runes))
}

// Main is the CLI: `session-activity [--window-min N] [--json]`, returning the
// exit code.
func Main(argv []string, cfg Config) int {
	if cfg.Stdout == nil {
		cfg.Stdout = os.Stdout
	}
	if cfg.Stderr == nil {
		cfg.Stderr = os.Stderr
	}
	windowMin := DefaultWindowMin
	asJSON := false
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		switch {
		case arg == "--json":
			asJSON = true
		case arg == "--window-min":
			if i+1 >= len(argv) {
				fmt.Fprintln(cfg.Stderr, "session-activity: error: argument --window-min: expected one argument")
				return 2
			}
			i++
			parsed, err := strconv.Atoi(argv[i])
			if err != nil {
				fmt.Fprintf(cfg.Stderr, "session-activity: error: argument --window-min: invalid int value: %q\n", argv[i])
				return 2
			}
			windowMin = parsed
		case strings.HasPrefix(arg, "--window-min="):
			value := strings.TrimPrefix(arg, "--window-min=")
			parsed, err := strconv.Atoi(value)
			if err != nil {
				fmt.Fprintf(cfg.Stderr, "session-activity: error: argument --window-min: invalid int value: %q\n", value)
				return 2
			}
			windowMin = parsed
		case arg == "-h" || arg == "--help":
			fmt.Fprintln(cfg.Stdout, "usage: session-activity [-h] [--window-min WINDOW_MIN] [--json]")
			return 0
		default:
			fmt.Fprintf(cfg.Stderr, "session-activity: error: unrecognized arguments: %s\n", arg)
			return 2
		}
	}
	result, err := Collect(context.Background(), windowMin, cfg)
	if err != nil {
		var regErr registryError
		if stderrors.As(err, &regErr) {
			fmt.Fprintln(cfg.Stdout, "session activity: unknown — registry unreadable (registry)")
		} else {
			fmt.Fprintf(cfg.Stdout, "session activity: unknown — %s\n", err)
		}
		return 2
	}
	if asJSON {
		_, _ = cfg.Stdout.Write(RenderJSON(result))
		_, _ = io.WriteString(cfg.Stdout, "\n")
		return 0
	}
	_, _ = cfg.Stdout.Write(RenderText(result))
	return 0
}
