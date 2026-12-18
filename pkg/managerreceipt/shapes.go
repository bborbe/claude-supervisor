// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerreceipt

import (
	"math"
	"regexp"
	"strings"
)

// OSC8 pattern: ESC ] 8 ; params ; URI ST (or BEL).
var osc8Pattern = regexp.MustCompile("\x1b\\]8;;[^\x1b\x07]*(?:\x1b\\\\|\x07)")

// refusalLine matches a producer's `<TOOL>-REFUSED:` line.
var refusalLine = regexp.MustCompile(`^[A-Z0-9][A-Z0-9-]*-REFUSED:`)

// readingsVerdicts are the declared vocabularies for each readings verdict family.
var readingsVerdicts = map[string]map[string]bool{
	"liveness":      {"LIVE": true, "ABSENT": true, "UNKNOWN": true},
	"in_flight":     {"in-flight": true, "parked": true, "quiet": true, "unread": true},
	"feed":          {"gated": true, "clear": true, "unread": true},
	"external_wait": {"external": true, "none": true, "unread": true},
}

// refusalToken returns the `<TOOL>-REFUSED` token on the artifact's first
// non-empty line, or "".
func refusalToken(text string) string {
	for _, line := range splitLines(text) {
		stripped := stripSpace(line)
		if stripped == "" {
			continue
		}
		location := refusalLine.FindStringIndex(stripped)
		if location == nil || location[0] != 0 {
			return ""
		}
		return stripped[:location[1]-1]
	}
	return ""
}

// needsYouShape reports whether text is the producer's own section shape.
func needsYouShape(text string) bool {
	body := stripSpace(text)
	return strings.HasPrefix(body, "Needs you (") || strings.Contains(body, "Nothing needs you.")
}

// frameTop reports whether line is a box-table top rule.
func frameTop(line string) bool {
	return strings.HasPrefix(line, "┌") && strings.HasSuffix(line, "┐")
}

// frameBottom reports whether line is a box-table bottom rule.
func frameBottom(line string) bool {
	return strings.HasPrefix(line, "└") && strings.HasSuffix(line, "┘")
}

// livenessMarker reports whether line is the tick's leading liveness marker.
func livenessMarker(line string) bool {
	return strings.Contains(line, "✓")
}

// sweepShape reports whether text is the sweep reader's rendered payload.
func sweepShape(text string) bool {
	stripped := osc8Pattern.ReplaceAllString(text, "")
	lines := []string{}
	for _, line := range splitLines(stripped) {
		if trimmed := stripSpace(line); trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	if len(lines) >= 2 && livenessMarker(lines[0]) && frameTop(lines[1]) {
		lines = lines[1:]
	}
	if len(lines) < 4 {
		return false
	}
	if !frameTop(lines[0]) || !frameBottom(lines[len(lines)-1]) {
		return false
	}
	for _, line := range lines[1 : len(lines)-1] {
		if strings.HasPrefix(line, "│") && strings.HasSuffix(line, "│") {
			return true
		}
	}
	return false
}

// readingsShape reports whether text is the readings document the producer writes.
func readingsShape(text string) bool {
	decoded, err := decodeJSON(text)
	if err != nil {
		return false
	}
	doc := asMap(decoded)
	if doc == nil {
		return false
	}
	if !isNumberOrBool(doc["recorded_at"]) {
		return false
	}
	feedState := asString(doc["feed_state"])
	if feedState != "read" && feedState != "partial" && feedState != "unread" {
		return false
	}
	rows := asMap(doc["rows"])
	if rows == nil {
		return false
	}
	for _, rawRow := range rows {
		row := asMap(rawRow)
		if row == nil {
			return false
		}
		for key, allowed := range readingsVerdicts {
			if !allowed[asString(row[key])] {
				return false
			}
		}
	}
	return true
}

// isNumberOrBool mirrors Python's `isinstance(x, (int, float))` quirk where a
// bool is accepted.
func isNumberOrBool(value any) bool {
	if _, ok := value.(bool); ok {
		return true
	}
	return isNumber(value)
}

// driveShape reports whether text is the drive leg's own report.
func driveShape(text string) bool {
	body := stripSpace(text)
	if body == "" {
		return false
	}
	for _, marker := range []string{"To open", "To resume", "Not resumed", "Escalated", "Nudged", "Reaped"} {
		if strings.Contains(body, marker) {
			return true
		}
	}
	return false
}

// digestShape reports whether text is the sweep reader's rendered digest.
func digestShape(text string) bool {
	for _, line := range splitLines(text) {
		trimmed := stripSpace(line)
		if trimmed == "" {
			continue
		}
		return strings.HasPrefix(trimmed, "DIGEST ") &&
			strings.Contains(trimmed, "sessions") &&
			strings.Contains(trimmed, "snapshot written:")
	}
	return false
}

// sweepRow is one parsed row's Status/Phase/Met cells.
type sweepRow [3]string

// sweepRows parses `{row name: (status, phase, met)}`, or nil when no header is
// recognised.
func sweepRows(text string) map[string]sweepRow {
	rows := map[string]sweepRow{}
	var header []string
	for _, line := range splitLines(text) {
		stripped := stripSpace(osc8Pattern.ReplaceAllString(line, ""))
		if !(strings.HasPrefix(stripped, "│") && strings.HasSuffix(stripped, "│")) {
			continue
		}
		inner := strings.Trim(stripped, "│")
		rawCells := strings.Split(inner, "│")
		cells := make([]string, 0, len(rawCells))
		for _, cell := range rawCells {
			cells = append(cells, stripSpace(cell))
		}
		if header == nil {
			if containsString(cells, "Status") && containsString(cells, "Phase") && containsString(cells, "Met") {
				header = cells
			}
			continue
		}
		if len(cells) < len(header) {
			continue
		}
		statusIndex := indexOf(header, "Status")
		phaseIndex := indexOf(header, "Phase")
		metIndex := indexOf(header, "Met")
		rows[cells[0]] = sweepRow{cells[statusIndex], cells[phaseIndex], cells[metIndex]}
	}
	if header == nil {
		return nil
	}
	return rows
}

// containsString reports whether values holds want.
func containsString(values []string, want string) bool {
	return indexOf(values, want) >= 0
}

// indexOf returns want's index, or -1.
func indexOf(values []string, want string) int {
	for index, value := range values {
		if value == want {
			return index
		}
	}
	return -1
}

// payloadBody drops the payload's own leading marker line.
func payloadBody(lines []string) []string {
	index := 0
	for index < len(lines) && !strings.HasPrefix(strings.TrimLeftFunc(lines[index], isSpaceRune), "┌") {
		index++
	}
	return lines[index:]
}

// isSpaceRune reports whether r is whitespace.
func isSpaceRune(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\v' || r == '\f'
}

// ceilInt returns math.ceil(value) as int.
func ceilInt(value float64) int {
	return int(math.Ceil(value))
}
