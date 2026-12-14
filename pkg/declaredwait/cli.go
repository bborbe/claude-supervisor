// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package declaredwait

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Run is the CLI entry point for `claude-wrapper declared-wait`.
//
// It reproduces `scripts/declared-wait.py` exactly: the flags are matched by
// MEMBERSHIP (the Python never uses argparse, so an unknown argument is ignored,
// not refused), the precedence is `--detail-json`, then `--verdicts`, then
// `--json`, and every mode exits 0.
func Run(argv []string, out, errOut io.Writer) int {
	cfg := Config{}
	if value, ok := flagValue(argv, "--now"); ok {
		seconds, err := strconv.ParseFloat(value, 64)
		if err == nil {
			cfg.Now = time.Unix(int64(seconds), 0)
		}
	}
	switch {
	case hasFlag(argv, "--latest-clock"):
		if clock, ok := latestClock(flagValueOr(argv, "--latest-clock", "")); ok {
			fmt.Fprintln(out, strconv.FormatFloat(clock, 'f', 1, 64))
		}
		return 0
	case hasFlag(argv, "--ends-text"):
		fmt.Fprintln(out, EndsText(flagValueOr(argv, "--ends-text", "")))
		return 0
	case hasFlag(argv, "--check"):
		return checkOne(cfg, flagValueOr(argv, "--check", ""), out, errOut)
	case hasFlag(argv, "--detail-json"):
		return detailJSON(cfg, out, errOut)
	case hasFlag(argv, "--verdicts"):
		return verdicts(cfg, out, errOut)
	case hasFlag(argv, "--json"):
		return idListJSON(cfg, out, errOut)
	default:
		return idList(cfg, out, errOut)
	}
}

// flagValue returns the argument after flag, and whether the flag was present.
func flagValue(argv []string, flag string) (string, bool) {
	for index, arg := range argv {
		if arg == flag {
			if index+1 < len(argv) {
				return argv[index+1], true
			}
			return "", true
		}
	}
	return "", false
}

// flagValueOr is flagValue with a fallback for an absent flag or a missing value.
func flagValueOr(argv []string, flag, fallback string) string {
	if value, ok := flagValue(argv, flag); ok && value != "" {
		return value
	}
	return fallback
}

// checkOne prints ONE session's record — the per-session form three Python
// consumers read through the module API (`open-queue`, `progress-window` and
// `manager-predispatch`), so the CLI must expose it too. `null` when the session
// declares no wait, which is the Python's own `None`.
func checkOne(cfg Config, sid string, out, errOut io.Writer) int {
	record, ok := WaitRecord(cfg, sid)
	if !ok {
		fmt.Fprintln(out, "null")
		return 0
	}
	if _, err := out.Write(encodeIndented(recordMap(record))); err != nil {
		fmt.Fprintf(errOut, "declared-wait: %s\n", err)
		return 1
	}
	return 0
}

// hasFlag reports whether argv carries the flag. The Python tests membership, so a
// flag anywhere in the list wins — order and extras are irrelevant.
func hasFlag(argv []string, flag string) bool {
	for _, arg := range argv {
		if arg == flag {
			return true
		}
	}
	return false
}

// detailJSON prints one record per DECLARING session — the 24 h escalation's input.
//
// A record whose `ts` is unreadable still renders, with `ts: null`, so the caller
// can name it unverifiable rather than silently dropping the row.
func detailJSON(cfg Config, out, errOut io.Writer) int {
	records := make([]any, 0, 8)
	for _, sid := range declaringSIDs(cfg) {
		record, ok := WaitRecord(cfg, sid)
		if !ok {
			continue
		}
		records = append(records, recordMap(record))
	}
	if _, err := out.Write(encodeIndented(records)); err != nil {
		fmt.Fprintf(errOut, "declared-wait: %s\n", err)
		return 1
	}
	return 0
}

// verdicts prints one TSV row per declaring session and a count summary on stderr.
func verdicts(cfg Config, out, errOut io.Writer) int {
	counts := map[string]int{}
	nowSeconds := float64(cfg.now().UnixNano()) / 1e9
	for _, sid := range declaringSIDs(cfg) {
		record, ok := WaitRecord(cfg, sid)
		if !ok {
			continue
		}
		age := "?"
		if record.LastTS != nil {
			minutes := math.Floor((nowSeconds - *record.LastTS) / 60)
			age = strconv.Itoa(int(minutes)) + "m"
		}
		fmt.Fprintf(out, "%s\t%s\t%s\t%s\t%s\n",
			sid, record.Verdict, record.Mechanism, age, truncateRunes(record.Ends, 100))
		counts[record.Verdict]++
		counts[record.Mechanism]++
	}
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", key, counts[key]))
	}
	fmt.Fprintln(errOut, strings.Join(parts, " · "))
	return 0
}

// idListJSON prints the declaring ids as one JSON array.
func idListJSON(cfg Config, out, errOut io.Writer) int {
	ids := declaredIDs(cfg)
	// Python's `json.dumps` default separators are `(", ", ": ")`, so the elements
	// are joined with a comma AND a space — `json.Marshal` would emit no space.
	quoted := make([]string, 0, len(ids))
	for _, sid := range ids {
		quoted = append(quoted, pyJSONString(sid))
	}
	fmt.Fprintln(out, "["+strings.Join(quoted, ", ")+"]")
	return 0
}

// idList prints the declaring ids one per line, then the count on stderr.
func idList(cfg Config, out, errOut io.Writer) int {
	ids := declaredIDs(cfg)
	for _, sid := range ids {
		fmt.Fprintln(out, sid)
	}
	fmt.Fprintf(errOut, "%d session(s) declare a wait\n", len(ids))
	return 0
}

// declaredIDs is every session whose newest `Stop` record carries a LIVE
// `⏰ Ends:` declaration, sorted.
func declaredIDs(cfg Config) []string {
	ids := DeclaredWaitIDs(cfg)
	sort.Strings(ids)
	return ids
}

// declaringSIDs is every session whose newest `Stop` record carries a non-empty
// `⏰ Ends:` slot, sorted — the set `--detail-json` and `--verdicts` walk.
//
// It is deliberately wider than declaredIDs: an EXPIRED declaration is still a
// record, and both of those modes exist to show it.
func declaringSIDs(cfg Config) []string {
	dir := StateDir(cfg.StateDir)
	paths, err := filepath.Glob(filepath.Join(dir, "*.events.jsonl"))
	if err != nil {
		return nil
	}
	sort.Strings(paths)
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		base := filepath.Base(path)
		out = append(out, strings.TrimSuffix(base, ".events.jsonl"))
	}
	return out
}

// recordMap renders one record with the Python's own key set.
func recordMap(record Record) map[string]any {
	return map[string]any{
		"session_id": record.SessionID,
		"ts":         pyNumber(record.TS),
		"last_ts":    pyNumber(record.LastTS),
		"ends":       record.Ends,
		"verdict":    record.Verdict,
		"mechanism":  record.Mechanism,
	}
}

// pyNumber renders a nullable epoch as Python's `json.dumps` does: `null` for an
// absent reading, and an integral float WITH its `.0`.
func pyNumber(value *float64) any {
	if value == nil {
		return nil
	}
	return json.Number(pyFloat(*value))
}

// pyFloat renders a float the way Python's `json.dumps` does for this ledger: an
// integral value keeps one decimal place (`4102444800.0`), never Go's `1e+09`.
func pyFloat(value float64) string {
	if !math.IsInf(value, 0) && !math.IsNaN(value) && value == math.Trunc(value) {
		return strconv.FormatFloat(value, 'f', 1, 64)
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// truncateRunes keeps the first limit code points, like a Python slice.
func truncateRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// encodeIndented renders value as Python's `json.dumps(…, indent=2,
// sort_keys=True)` plus the trailing newline the Python printed by hand.
//
// ⚠️ Three Python details are load-bearing and none is Go's default: keys sorted
// (Go's map iteration is random), HTML characters NOT escaped, and every
// non-ASCII rune written as a `\uXXXX` escape (`ensure_ascii=True`). The escaping
// mirrors `pkg/criteriagate`, `pkg/managerliveness` and `pkg/driveledger`, which
// carry the same pair for their own ports.
func encodeIndented(value any) []byte {
	var out strings.Builder
	writeIndented(&out, value, 0)
	out.WriteByte('\n')
	return []byte(out.String())
}

// writeIndented renders value at the given depth, two spaces per level.
func writeIndented(out *strings.Builder, value any, depth int) {
	switch typed := value.(type) {
	case nil:
		out.WriteString("null")
	case bool:
		if typed {
			out.WriteString("true")
			return
		}
		out.WriteString("false")
	case string:
		out.WriteString(pyJSONString(typed))
	case json.Number:
		out.WriteString(typed.String())
	case []any:
		writeArray(out, typed, depth)
	case map[string]any:
		writeObject(out, typed, depth)
	default:
		out.WriteString(pyJSONString(fmt.Sprint(typed)))
	}
}

// writeArray renders a JSON array with one element per line.
func writeArray(out *strings.Builder, items []any, depth int) {
	if len(items) == 0 {
		out.WriteString("[]")
		return
	}
	out.WriteString("[\n")
	for index, item := range items {
		writeIndent(out, depth+1)
		writeIndented(out, item, depth+1)
		if index < len(items)-1 {
			out.WriteByte(',')
		}
		out.WriteByte('\n')
	}
	writeIndent(out, depth)
	out.WriteByte(']')
}

// writeObject renders a JSON object with keys SORTED — Python's `sort_keys=True`.
func writeObject(out *strings.Builder, object map[string]any, depth int) {
	if len(object) == 0 {
		out.WriteString("{}")
		return
	}
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out.WriteString("{\n")
	for index, key := range keys {
		writeIndent(out, depth+1)
		out.WriteString(pyJSONString(key))
		out.WriteString(": ")
		writeIndented(out, object[key], depth+1)
		if index < len(keys)-1 {
			out.WriteByte(',')
		}
		out.WriteByte('\n')
	}
	writeIndent(out, depth)
	out.WriteByte('}')
}

// writeIndent writes depth levels of two spaces.
func writeIndent(out *strings.Builder, depth int) {
	for range depth {
		out.WriteString("  ")
	}
}

// pyJSONString renders a string as `json.dumps` does with `ensure_ascii=True`.
func pyJSONString(text string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, char := range text {
		switch {
		case char == '"':
			out.WriteString(`\"`)
		case char == '\\':
			out.WriteString(`\\`)
		case char == '\n':
			out.WriteString(`\n`)
		case char == '\r':
			out.WriteString(`\r`)
		case char == '\t':
			out.WriteString(`\t`)
		case char == '\b':
			out.WriteString(`\b`)
		case char == '\f':
			out.WriteString(`\f`)
		case char < 0x20:
			fmt.Fprintf(&out, `\u%04x`, char)
		case char <= 0x7f:
			out.WriteRune(char)
		case char <= 0xffff:
			fmt.Fprintf(&out, `\u%04x`, char)
		default:
			high, low := utf16Encode(char)
			fmt.Fprintf(&out, `\u%04x\u%04x`, high, low)
		}
	}
	out.WriteByte('"')
	return out.String()
}

// utf16Encode returns the surrogate pair for a rune above the BMP.
func utf16Encode(char rune) (rune, rune) {
	char -= 0x10000
	return 0xd800 + (char >> 10), 0xdc00 + (char & 0x3ff)
}
