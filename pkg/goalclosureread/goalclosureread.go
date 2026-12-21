// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package goalclosureread reads one subject page's closure evidence — its two closure
// sections, counted apart.
//
// ⚠️ **`--kind` is not cosmetic: the two tiers close on DIFFERENT evidence.** A goal and
// a task close on `# Success Criteria` + `# Definition of Done`; a topic closes on
// `# Success Criteria` + `# Completion Gate`.
//
// ⚠️ **The verdict names its BASIS**: `CLOSE (basis: boxes)` means every box is ticked
// and the page records no measurement; `CLOSE (basis: measurement)` means the page's own
// `## Final measurement` block was read and every criterion reads `MET`. A block
// carrying a `NOT MET` reads `OPEN (basis: measurement)` however the boxes read.
//
// ⚠️ **An empty or unrecognised section is UNMEASURABLE, never complete.** A section
// with no box at all satisfies "every box reads [x]" vacuously.
//
// ⚠️ **Any marker that is not `x`/`X`/space/`/` counts as OPEN** — the safe direction is
// to refuse the close rather than to guess.
package goalclosureread

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"syscall"
)

// TerminalStatuses stop a closed page being re-closed on every later tick.
var TerminalStatuses = []string{"completed", "aborted"}

// DodRequiredAsOf is the date the vault began requiring a `# Definition of Done` on goals.
const DodRequiredAsOf = "2026-06-26"

var (
	boxPattern      = regexp.MustCompile(`(?m)^[ \t]*[-*+][ \t]*\[(.)\]`)
	headerFence     = regexp.MustCompile(`(?s)\A---\n(.*?)\n---\n`)
	isoDate         = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])($|[T ]\d{2}:\d{2})`)
	listMarker      = regexp.MustCompile(`^\s*(?:[-*+]|\d+[.)])\s+`)
	listItem        = regexp.MustCompile(`(?m)^[ \t]*(?:[-*+]|\d+\.)[ \t]+\S`)
	measurementLine = regexp.MustCompile(`^\s*-\s*(?P<id>SC\d+)\s+bar\s*=\s*(?P<bar>.+?)\s+measured\s*=\s*(?P<measured>.+?)\s+verdict\s*=\s*(?P<verdict>MET|NOT MET)\s*$`)
	scLabel         = regexp.MustCompile(`(?m)^[ \t]*[-*+][ \t]*\[.\][ \t]*\*\*(SC\d+)\b`)
	// checkboxRegex mirrors vault-cli's storage.CheckboxRegex byte for byte — the `(?m)`
	// flag is applied at compile time below so the literal itself stays identical
	// (check-checkbox-regex-drift compares it against upstream).
	checkboxRegex = `^(\s*)[-*] \[([ x/])\] (.+)$`
	verbBox       = regexp.MustCompile("(?m)" + checkboxRegex)
)

// Section is one closure section's expected name and strictness.
type Section struct {
	Name   string
	Strict bool
}

// SectionsByKind is the closure sections each kind closes on.
var SectionsByKind = map[string][]Section{
	"goal":  {{"Success Criteria", false}, {"Definition of Done", false}},
	"task":  {{"Success Criteria", false}, {"Definition of Done", false}},
	"topic": {{"Success Criteria", false}, {"Completion Gate", true}},
}

// Normalise folds CRLF/CR to LF and drops a leading BOM.
func Normalise(text string) string {
	text = strings.TrimPrefix(text, string(rune(0xFEFF)))
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.ReplaceAll(text, "\r", "\n")
}

// StripFences removes fenced code blocks; ok is false when a fence is never closed.
func StripFences(text string) (string, bool) {
	var out strings.Builder
	inFence := false
	marker := ""
	lines := strings.SplitAfter(Normalise(text), "\n")
	for _, line := range lines {
		stripped := strings.TrimLeft(line, " \t")
		if inFence {
			if strings.HasPrefix(stripped, marker) {
				inFence = false
			}
			continue
		}
		if strings.HasPrefix(stripped, "```") || strings.HasPrefix(stripped, "~~~") {
			inFence = true
			marker = stripped[:3]
			continue
		}
		out.WriteString(line)
	}
	return out.String(), !inFence
}

func field(text, name string) *string {
	match := headerFence.FindStringSubmatch(Normalise(text))
	if match == nil {
		return nil
	}
	for _, line := range strings.Split(match[1], "\n") {
		if strings.HasPrefix(line, name+":") {
			value := strings.TrimSpace(strings.SplitN(line, ":", 2)[1])
			value = strings.Trim(value, "'\"")
			if value == "" {
				return nil
			}
			return &value
		}
	}
	return nil
}

// Tally is (done, open) for one section.
type Tally struct {
	Done int
	Open int
}

// SectionOf returns the tally for one `# <name>` section, or nil when it is absent.
func SectionOf(body *string, name string, strict bool) *Tally {
	if body == nil {
		return nil
	}
	content, found := sectionText(*body, "# "+name, func(line string) bool {
		return strings.HasPrefix(line, "# ")
	})
	if !found {
		return nil
	}
	done, open := 0, 0
	for _, marker := range boxPattern.FindAllStringSubmatch(content, -1) {
		if marker[1] == "x" || marker[1] == "X" {
			done++
		} else {
			open++
		}
	}
	if strict && len(listItem.FindAllString(content, -1)) != done+open {
		return nil
	}
	return &Tally{Done: done, Open: open}
}

// sectionText returns the body of a section whose heading line is `heading` (trailing
// whitespace allowed) up to the next line for which `ends` is true, or the end of the
// text. Python's regex used a lookahead, which RE2 does not have.
func sectionText(body, heading string, ends func(string) bool) (string, bool) {
	lines := strings.SplitAfter(body, "\n")
	start := -1
	for index, line := range lines {
		trimmed := strings.TrimRight(strings.TrimSuffix(line, "\n"), " \t")
		if strings.TrimRight(heading, " ") == trimmed || strings.HasPrefix(trimmed, heading) && strings.TrimSpace(strings.TrimPrefix(trimmed, heading)) == "" {
			start = index + 1
			break
		}
	}
	if start == -1 {
		return "", false
	}
	var out strings.Builder
	for index := start; index < len(lines); index++ {
		if ends(strings.TrimRight(lines[index], "\n")) {
			break
		}
		out.WriteString(lines[index])
	}
	return out.String(), true
}

// HasDodHeading reports whether any line is a Definition of Done heading, in any shape.
func HasDodHeading(body *string) bool {
	if body == nil {
		return false
	}
	for _, line := range strings.Split(*body, "\n") {
		text := strings.TrimSpace(line)
		text = strings.TrimLeft(text, ">")
		text = strings.TrimSpace(text)
		text = strings.TrimLeft(text, "#")
		text = strings.TrimSpace(text)
		text = strings.TrimSpace(listMarker.ReplaceAllString(text, ""))
		text = strings.TrimSpace(strings.Trim(text, "*_"))
		normalised := strings.Join(strings.Fields(strings.ToLower(text)), " ")
		if strings.HasPrefix(normalised, "definition of done") {
			return true
		}
	}
	return false
}

// DodExempt reports whether an ABSENT `# Definition of Done` must not block closure.
func DodExempt(kind string, created *string) bool {
	if kind != "goal" {
		return false
	}
	if created == nil {
		return true
	}
	return isoDate.MatchString(*created) && *created < DodRequiredAsOf
}

// ExemptionFor is the one entry point for the grandfathered-DoD exemption.
func ExemptionFor(kind, text string, body *string) bool {
	hasHeaderFence := headerFence.MatchString(Normalise(text))
	return body != nil && hasHeaderFence && !HasDodHeading(body) && DodExempt(kind, field(text, "created"))
}

// VerdictOf is the box-only verdict.
func VerdictOf(status string, sections map[string]*Tally, order []string, dodMayBeAbsent bool) string {
	if contains(TerminalStatuses, strings.ToLower(strings.TrimSpace(status))) {
		return "TERMINAL"
	}
	for _, name := range order {
		tally := sections[name]
		if tally == nil {
			if dodMayBeAbsent && name == "Definition of Done" {
				continue
			}
			return "UNMEASURABLE"
		}
		if tally.Done+tally.Open == 0 {
			return "UNMEASURABLE"
		}
	}
	for _, name := range order {
		if tally := sections[name]; tally != nil && tally.Open > 0 {
			return "OPEN"
		}
	}
	return "CLOSE"
}

// Measurement is the page's own recorded measurement.
type Measurement struct {
	Present bool
	Rows    []map[string]string // nil when present but unreadable
}

// ReadMeasurement parses the `## Final measurement` block.
func ReadMeasurement(body *string) Measurement {
	if body == nil {
		return Measurement{}
	}
	content, found := sectionText(*body, "## Final measurement", func(line string) bool {
		return strings.HasPrefix(line, "# ") || strings.HasPrefix(line, "## ")
	})
	if !found {
		return Measurement{}
	}
	var rows []map[string]string
	for _, line := range strings.Split(content, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		hit := measurementLine.FindStringSubmatch(line)
		if hit == nil {
			return Measurement{Present: true, Rows: nil}
		}
		row := map[string]string{}
		for index, name := range measurementLine.SubexpNames() {
			if name != "" {
				row[name] = hit[index]
			}
		}
		rows = append(rows, row)
	}
	return Measurement{Present: true, Rows: rows}
}

// ScLabels returns the `SCn` ids the page's `# Success Criteria` section carries.
func ScLabels(body *string) map[string]bool {
	labels := map[string]bool{}
	if body == nil {
		return labels
	}
	content, found := sectionText(*body, "# Success Criteria", func(line string) bool {
		return strings.HasPrefix(line, "# ")
	})
	if !found {
		return labels
	}
	for _, id := range scLabel.FindAllStringSubmatch(content, -1) {
		labels[id[1]] = true
	}
	return labels
}

func measurementContradicts(m Measurement, labels map[string]bool) (bool, bool) {
	if !m.Present {
		return false, false
	}
	if m.Rows == nil {
		return false, true
	}
	for _, row := range m.Rows {
		if row["verdict"] == "NOT MET" {
			return true, false
		}
	}
	ids := map[string]bool{}
	for _, row := range m.Rows {
		ids[row["id"]] = true
	}
	if len(ids) != len(m.Rows) {
		return false, true
	}
	if len(labels) == 0 {
		return false, true
	}
	for label := range labels {
		if !ids[label] {
			return false, true
		}
	}
	return false, false
}

// ClosureOf returns (verdict, basis).
func ClosureOf(status string, sections map[string]*Tally, order []string, dodMayBeAbsent bool,
	measurement Measurement, labels map[string]bool) (string, string) {
	base := VerdictOf(status, sections, order, dodMayBeAbsent)
	if base == "TERMINAL" || base == "UNMEASURABLE" {
		return base, ""
	}
	contradicted, unreadable := measurementContradicts(measurement, labels)
	if contradicted || unreadable {
		return "OPEN", "measurement"
	}
	if base == "OPEN" {
		return "OPEN", "boxes"
	}
	if measurement.Present {
		return "CLOSE", "measurement"
	}
	return "CLOSE", "boxes"
}

// VerbOpenBoxes counts the boxes `vault-cli task complete` would refuse on.
func VerbOpenBoxes(text string) int {
	count := 0
	for _, match := range verbBox.FindAllStringSubmatch(text, -1) {
		if match[2] == " " || match[2] == "/" {
			count++
		}
	}
	return count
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

// Run is `goal-closure-read [--kind goal|task|topic] <page>`.
func Run(argv []string, out, errOut io.Writer) int {
	var args []string
	kind := "goal"
	rest := append([]string{}, argv...)
	for len(rest) > 0 {
		arg := rest[0]
		rest = rest[1:]
		switch {
		case arg == "--kind":
			if len(rest) == 0 {
				fmt.Fprintln(errOut, "--kind needs a value: goal, task or topic")
				return 2
			}
			kind = rest[0]
			rest = rest[1:]
		case strings.HasPrefix(arg, "--kind="):
			kind = strings.SplitN(arg, "=", 2)[1]
		default:
			args = append(args, arg)
		}
	}
	_, known := SectionsByKind[kind]
	if len(args) != 1 || !known {
		fmt.Fprintln(errOut, "usage: goal-closure-read [--kind goal|task|topic] <page>")
		return 2
	}
	path := args[0]
	body, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(errOut, "cannot read %s: %s\n", path, osErrorMessage(err))
		return 2
	}
	text := Normalise(string(body))

	status := field(text, "status")
	created := field(text, "created")
	stripped, fencedOK := StripFences(text)
	var bodyPtr *string
	if fencedOK {
		bodyPtr = &stripped
	}
	order := []string{}
	sections := map[string]*Tally{}
	for _, section := range SectionsByKind[kind] {
		order = append(order, section.Name)
		sections[section.Name] = SectionOf(bodyPtr, section.Name, section.Strict)
	}
	exempt := ExemptionFor(kind, text, bodyPtr)
	measurement := Measurement{}
	labels := map[string]bool{}
	if kind == "goal" {
		measurement = ReadMeasurement(bodyPtr)
		labels = ScLabels(bodyPtr)
	}
	verdict, basis := ClosureOf(deref(status), sections, order, exempt, measurement, labels)
	verbOpen := 0
	if kind == "task" {
		verbOpen = VerbOpenBoxes(text)
	}
	if verdict == "CLOSE" && verbOpen > 0 {
		verdict, basis = "OPEN", "boxes"
	}

	shownStatus := deref(status)
	if shownStatus == "" {
		shownStatus = "ABSENT"
	}
	fmt.Fprintf(out, "status: %s\n", shownStatus)
	if !fencedOK {
		fmt.Fprintln(out, "fences: UNTERMINATED — the section bodies cannot be measured")
	}
	for _, name := range order {
		tally := sections[name]
		if tally == nil {
			if fencedOK && exempt && name == "Definition of Done" {
				createdText := deref(created)
				if createdText == "" {
					createdText = "absent"
				}
				fmt.Fprintf(out, "%s: ABSENT — grandfathered (created %s < %s)\n",
					name, createdText, DodRequiredAsOf)
			} else if fencedOK {
				fmt.Fprintf(out, "%s: MISSING\n", name)
			} else {
				fmt.Fprintf(out, "%s: UNREADABLE\n", name)
			}
		} else if tally.Done+tally.Open == 0 {
			fmt.Fprintf(out, "%s: 0 boxes — unmeasurable\n", name)
		} else {
			fmt.Fprintf(out, "%s: %d done, %d open\n", name, tally.Done, tally.Open)
		}
	}
	if kind == "task" {
		fmt.Fprintf(out, "Whole page (task complete's gate): %d open\n", verbOpen)
	}
	if basis != "" {
		fmt.Fprintf(out, "VERDICT: %s (basis: %s)\n", verdict, basis)
	} else {
		fmt.Fprintf(out, "VERDICT: %s\n", verdict)
	}
	if verdict == "CLOSE" {
		return 0
	}
	return 1
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
