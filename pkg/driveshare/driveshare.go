// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package driveshare computes the round's share: detected problems that ended in a
// verified action.
//
//	share: <verified>/<detected> (<pct>%)        or        share: 0/0 (n/a)
//
// ⚠️ **A drafted action is not a sent one.** `nudge: drafted` means a message was
// composed, not that it reached anyone. When the caller passes `--sent` (the session ids
// it actually sent to or posted a card for) that set is the only authority; without it
// the draft stands in and the block's header says so.
//
// ⚠️ **The round start is the comparison point**, a floor rather than the action's own
// timestamp: movement after the round start is attributable to the round for exactly the
// rows this measures.
//
// ⚠️ **A silently skipped row is the defect this exists to remove.** A row whose class
// token is not recognised is counted as `unparsed` and printed, never dropped.
package driveshare

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Refused is the exit code for an input this tool will not compute from.
const Refused = 2

// DetectedClasses are the digest classes that make a row a detected problem.
var DetectedClasses = []string{"stalled", "parked"}

// DigestClasses is every class a CLASSIFICATION row can carry.
var DigestClasses = []string{
	"progressing", "stalled", "parked", "finished", "unclassified", "held",
	"stood-down", "asleep-until", "lapsed", "done", "blocked", "error",
	"error-marked", "deferred", "orphan",
}

var (
	classTokenPattern = regexp.MustCompile(`^[^a-z]*([a-z][a-z-]*)`)
	roundPattern      = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})T(\d{2})[-:](\d{2})[-:](\d{2})Z?$`)
	sidPattern        = regexp.MustCompile(`\[([^\]]+)\]`)
)

// ClassToken is the class word inside a cell, ignoring a qualifier or decoration.
func ClassToken(cell string) string {
	match := classTokenPattern.FindStringSubmatch(strings.ToLower(cell))
	if match == nil {
		return ""
	}
	return match[1]
}

func homeDir() string {
	if value := os.Getenv("HOME"); value != "" {
		return value
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// ProjectsDir is where Claude Code keeps per-session transcripts.
func ProjectsDir() string {
	if override := os.Getenv("SUPERVISOR_PROJECTS_DIR"); override != "" {
		return expandUser(override)
	}
	return filepath.Join(homeDir(), ".claude", "projects")
}

func expandUser(path string) string {
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(homeDir(), path[2:])
	}
	return path
}

// RoundEpoch is the round tag as epoch seconds, or nil when it is not a round tag.
func RoundEpoch(value string) *float64 {
	match := roundPattern.FindStringSubmatch(strings.TrimSpace(value))
	if match == nil {
		return nil
	}
	parts := make([]int, 6)
	for index := 0; index < 6; index++ {
		parsed, err := strconv.Atoi(match[index+1])
		if err != nil {
			return nil
		}
		parts[index] = parsed
	}
	stamp := time.Date(parts[0], time.Month(parts[1]), parts[2], parts[3], parts[4], parts[5], 0, time.UTC)
	seconds := float64(stamp.Unix())
	return &seconds
}

// TranscriptTs is the session transcript's last-message timestamp, or nil when unreadable.
func TranscriptTs(sid string) *float64 {
	if sid == "" {
		return nil
	}
	matches, err := filepath.Glob(filepath.Join(ProjectsDir(), "*", sid+"*.jsonl"))
	if err != nil {
		return nil
	}
	var newest *float64
	for _, path := range matches {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		stamp := float64(info.ModTime().UnixNano()) / 1e9
		if newest == nil || stamp > *newest {
			value := stamp
			newest = &value
		}
	}
	return newest
}

// TaskMtime is the task file's mtime, or nil when absent or unreadable.
func TaskMtime(path string) *float64 {
	if path == "" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	stamp := float64(info.ModTime().UnixNano()) / 1e9
	return &stamp
}

// RowCells splits one row's cell stream on `·`, or on whitespace for the compact render.
func RowCells(text string) []string {
	if strings.Contains(text, "·") {
		var cells []string
		for _, cell := range strings.Split(text, "·") {
			trimmed := strings.TrimSpace(cell)
			if trimmed != "" {
				cells = append(cells, trimmed)
			}
		}
		return cells
	}
	return strings.Fields(text)
}

// ClassInCells is the class token among the first three cells.
func ClassInCells(cells []string) string {
	limit := len(cells)
	if limit > 3 {
		limit = 3
	}
	for _, cell := range cells[:limit] {
		token := ClassToken(cell)
		if contains(DigestClasses, token) && !strings.HasSuffix(strings.ToLower(cell), ".md") {
			return token
		}
	}
	return ""
}

// ClassificationPresent reports whether the digest carries a CLASSIFICATION heading.
func ClassificationPresent(path string) bool {
	body, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, line := range splitLines(string(body)) {
		if strings.HasPrefix(line, "CLASSIFICATION") {
			return true
		}
	}
	return false
}

// ClassRow is one recognised CLASSIFICATION row.
type ClassRow struct {
	Name  string
	Sid   string
	Class string
}

// DigestRows parses the digest's CLASSIFICATION section. ok is false on a read error.
func DigestRows(path string) ([]ClassRow, int, bool) {
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, false
	}
	lines := splitLines(string(body))
	var rows []ClassRow
	unparsed := 0
	inside := false
	for _, line := range lines {
		if strings.HasPrefix(line, "CLASSIFICATION") {
			inside = true
			continue
		}
		if !inside {
			continue
		}
		stripped := strings.TrimSpace(line)
		if stripped == "" {
			continue
		}
		if line != "" && line[0] != ' ' && line[0] != '\t' {
			break
		}
		for _, text := range strings.Split(stripped, " || ") {
			text = strings.TrimSpace(text)
			if text == "" {
				continue
			}
			if strings.HasPrefix(text, "(") {
				continue
			}
			match := sidPattern.FindStringSubmatchIndex(text)
			sid8 := ""
			name := text
			rest := text
			if match != nil {
				sid8 = text[match[2]:match[3]]
				name = strings.TrimSpace(text[:match[0]])
				rest = text[match[1]:]
			}
			klass := ClassInCells(RowCells(rest))
			if klass == "" {
				unparsed++
				continue
			}
			rows = append(rows, ClassRow{Name: name, Sid: sid8, Class: klass})
		}
	}
	return rows, unparsed, true
}

func splitLines(text string) []string {
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// Entry is one drive-leg ledger entry.
type Entry struct {
	SessionID          string
	Name               string
	Verdict            string
	Nudge              string
	TaskFile           string
	ReprobeVerdict     string
	UnverifiableAction string
}

func parseEntry(raw map[string]any) Entry {
	str := func(key string) string {
		if value, ok := raw[key].(string); ok {
			return value
		}
		return ""
	}
	return Entry{
		SessionID:          str("session_id"),
		Name:               str("name"),
		Verdict:            str("verdict"),
		Nudge:              str("nudge"),
		TaskFile:           str("task_file"),
		ReprobeVerdict:     str("reprobe_verdict"),
		UnverifiableAction: str("unverifiable_action"),
	}
}

func (e Entry) nudge() string {
	if e.Nudge == "" {
		return "none"
	}
	return e.Nudge
}

// ActionTaken reports whether this round acted on the row.
func ActionTaken(entry Entry, sid string, sent map[string]bool) bool {
	if sent != nil {
		return sid != "" && sent[sid]
	}
	if entry.nudge() == "drafted" {
		return true
	}
	return entry.UnverifiableAction != ""
}

// ShareRow is one detected problem and whether its action verified.
type ShareRow struct {
	Name     string
	Sid      string
	Class    string
	Action   string
	Verified bool
	Evidence string
}

type detectedRow struct {
	name  string
	sid   string
	class string
	entry *Entry
}

// Measure returns one row per detected problem.
func Measure(classes []ClassRow, entries []Entry, start *float64,
	transcriptTsFn func(string) *float64, taskMtimeFn func(string) *float64,
	sent map[string]bool) []ShareRow {
	bySid := map[string]Entry{}
	for _, entry := range entries {
		if entry.SessionID != "" {
			bySid[entry.SessionID] = entry
		}
	}
	lookup := func(key string) (Entry, bool) {
		if entry, ok := bySid[key]; ok {
			return entry, true
		}
		for sid, entry := range bySid {
			if key != "" && strings.HasPrefix(sid, key) {
				return entry, true
			}
		}
		return Entry{}, false
	}
	detected := map[string]*detectedRow{}
	for _, class := range classes {
		key := class.Sid
		if key == "" {
			key = class.Name
		}
		if contains(DetectedClasses, class.Class) || strings.Contains(strings.ToLower(class.Class), "error") {
			detected[key] = &detectedRow{name: class.Name, sid: class.Sid, class: class.Class}
		}
	}
	for sid, entry := range bySid {
		if entry.Verdict != "unverifiable" {
			continue
		}
		if strings.TrimSpace(entry.ReprobeVerdict) != "" {
			continue
		}
		key := ""
		if len(sid) >= 8 {
			key = sid[:8]
		}
		if key == "" {
			key = entry.Name
		}
		if key == "" {
			key = "?"
		}
		row, ok := detected[key]
		if !ok {
			name := entry.Name
			if name == "" {
				name = "?"
			}
			short := ""
			if len(sid) >= 8 {
				short = sid[:8]
			}
			row = &detectedRow{name: name, sid: short, class: "unverifiable"}
			detected[key] = row
		}
		copied := entry
		row.entry = &copied
		if !contains(DetectedClasses, row.class) {
			row.class = "unverifiable"
		}
	}

	keys := make([]string, 0, len(detected))
	for key := range detected {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var out []ShareRow
	for _, key := range keys {
		row := detected[key]
		entry := Entry{}
		if row.entry != nil {
			entry = *row.entry
		} else if found, ok := lookup(key); ok {
			entry = found
		}
		acted := ActionTaken(entry, row.sid, sent)
		evidence := ""
		verified := false
		if !acted {
			drafted := entry.nudge() == "drafted" || entry.UnverifiableAction != ""
			if sent != nil && drafted {
				evidence = "drafted, not sent"
			} else {
				evidence = "no action taken"
			}
		} else {
			var moved []string
			if start != nil {
				stamp := transcriptTsFn(row.sid)
				if stamp != nil && *stamp > *start {
					moved = append(moved, "transcript advanced")
				}
				when := taskMtimeFn(strings.TrimSpace(entry.TaskFile))
				if when != nil && *when > *start {
					moved = append(moved, "task file changed")
				}
			}
			if len(moved) > 0 {
				verified = true
				evidence = strings.Join(moved, " + ")
			} else {
				evidence = "no movement after the round start"
			}
		}
		action := "no action"
		if acted {
			action = "action"
		}
		out = append(out, ShareRow{
			Name: row.name, Sid: row.sid, Class: row.class,
			Action: action, Verified: verified, Evidence: evidence,
		})
	}
	return out
}

// Render is the SHARE block plus the one line the round prints.
func Render(rows []ShareRow, sentKnown bool, unparsed int) string {
	lines := []string{"SHARE — detected problems ending in a verified action"}
	if !sentKnown {
		lines = append(lines, "  ⚠️ send state unknown — an action counts as taken when it was DRAFTED, so "+
			"this numerator can credit a message that never left")
	}
	if unparsed > 0 {
		lines = append(lines, fmt.Sprintf(
			"  ⚠️ %d CLASSIFICATION line(s) could not be read as a row — no class token in "+
				"`DIGEST_CLASSES` at the class column — and are NOT in the denominator below. "+
				"Add the class to `DIGEST_CLASSES` in drive-share.py if it is a real one.", unparsed))
	}
	for _, row := range rows {
		name := row.Name
		if name == "" {
			name = "?"
		}
		sid := row.Sid
		if sid == "" {
			sid = "?"
		}
		verified := "not verified"
		if row.Verified {
			verified = "verified"
		}
		lines = append(lines, fmt.Sprintf("  %s [%s] · %s · %s · %s · %s",
			name, sid, row.Class, row.Action, verified, row.Evidence))
	}
	if len(rows) == 0 {
		lines = append(lines, "  (none)")
	}
	verified := 0
	for _, row := range rows {
		if row.Verified {
			verified++
		}
	}
	detected := len(rows)
	if detected == 0 {
		lines = append(lines, "share: 0/0 (n/a)")
	} else {
		lines = append(lines, fmt.Sprintf("share: %d/%d (%.0f%%)",
			verified, detected, 100.0*float64(verified)/float64(detected)))
	}
	return strings.Join(lines, "\n")
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func osErrorMessage(err error) string {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		var errno syscall.Errno
		if errors.As(pathErr.Err, &errno) {
			text := errno.Error()
			if text != "" {
				text = strings.ToUpper(text[:1]) + text[1:]
			}
			return fmt.Sprintf("[Errno %d] %s: '%s'", int(errno), text, pathErr.Path)
		}
	}
	return err.Error()
}

func pyRepr(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "\\'") + "'"
}

// Run is `drive-share share --round R --digest PATH [--entries PATH] [--sent PATH]`.
func Run(argv []string, out, errOut interface{ Write([]byte) (int, error) }) int {
	if len(argv) == 0 || argv[0] != "share" {
		fmt.Fprintln(errOut, "usage: drive-share share --round ROUND --digest DIGEST [--entries ENTRIES] [--sent SENT]")
		return Refused
	}
	var round, digest, entriesPath, sentPath string
	roundSet, digestSet := false, false
	rest := argv[1:]
	for index := 0; index < len(rest); index++ {
		name, inline, inlineSet := strings.Cut(rest[index], "=")
		value := func() (string, bool) {
			if inlineSet {
				return inline, true
			}
			if index+1 >= len(rest) {
				return "", false
			}
			index++
			return rest[index], true
		}
		switch name {
		case "--round":
			read, ok := value()
			if !ok {
				return usage(errOut, "argument --round: expected one argument")
			}
			round, roundSet = read, true
		case "--digest":
			read, ok := value()
			if !ok {
				return usage(errOut, "argument --digest: expected one argument")
			}
			digest, digestSet = read, true
		case "--entries":
			read, ok := value()
			if !ok {
				return usage(errOut, "argument --entries: expected one argument")
			}
			entriesPath = read
		case "--sent":
			read, ok := value()
			if !ok {
				return usage(errOut, "argument --sent: expected one argument")
			}
			sentPath = read
		default:
			return usage(errOut, "unrecognized arguments: "+rest[index])
		}
	}
	if !roundSet || !digestSet {
		missing := "--round"
		if roundSet {
			missing = "--digest"
		}
		return usage(errOut, "the following arguments are required: "+missing)
	}
	return cmdShare(round, digest, entriesPath, sentPath, out, errOut)
}

func usage(errOut interface{ Write([]byte) (int, error) }, message string) int {
	fmt.Fprintln(errOut, "usage: drive-share share --round ROUND --digest DIGEST [--entries ENTRIES] [--sent SENT]")
	fmt.Fprintf(errOut, "drive-share: error: %s\n", message)
	return 2
}

func cmdShare(round, digest, entriesPath, sentPath string, out, errOut interface{ Write([]byte) (int, error) }) int {
	rows, unparsed, ok := DigestRows(digest)
	if !ok {
		fmt.Fprintf(errOut, "drive-share: digest unreadable at %s -- refusing to report a share over a "+
			"classification that could not be read\n", digest)
		return Refused
	}
	if len(rows) == 0 && unparsed == 0 && !ClassificationPresent(digest) {
		fmt.Fprintf(errOut, "drive-share: digest at %s carries no CLASSIFICATION section -- refusing to "+
			"report a share over a classification that could not be found\n", digest)
		return Refused
	}
	var entries []Entry
	if entriesPath != "" {
		body, err := os.ReadFile(entriesPath)
		if err != nil {
			fmt.Fprintf(errOut, "drive-share: entries unreadable: %s\n", osErrorMessage(err))
			return Refused
		}
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			fmt.Fprintf(errOut, "drive-share: entries unreadable: %s\n", err.Error())
			return Refused
		}
		rawEntries, ok := payload["entries"].([]any)
		if !ok {
			fmt.Fprintln(errOut, "drive-share: entries payload carries no `entries` list -- nothing measured")
			return Refused
		}
		for _, item := range rawEntries {
			if object, ok := item.(map[string]any); ok {
				entries = append(entries, parseEntry(object))
			}
		}
	}
	var start *float64
	if round != "" {
		start = RoundEpoch(round)
		if start == nil {
			fmt.Fprintf(errOut, "drive-share: round tag %s is not a round timestamp -- refusing to measure "+
				"against an unknown start\n", pyRepr(round))
			return Refused
		}
	}
	var sent map[string]bool
	if sentPath != "" {
		body, err := os.ReadFile(sentPath)
		if err != nil {
			fmt.Fprintf(errOut, "drive-share: sent list unreadable: %s\n", osErrorMessage(err))
			return Refused
		}
		sent = map[string]bool{}
		for _, line := range splitLines(string(body)) {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			if len(trimmed) > 8 {
				trimmed = trimmed[:8]
			}
			sent[trimmed] = true
		}
	}
	fmt.Fprintln(out, Render(Measure(rows, entries, start, TranscriptTs, TaskMtime, sent), sent != nil, unparsed))
	return 0
}
