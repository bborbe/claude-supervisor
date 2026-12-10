// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// isoPattern covers the shapes Python's `datetime.fromisoformat` accepts that
// this fleet writes or could plausibly type: a date (extended or basic), then
// optionally ONE separator character and a time (extended or basic, with an
// optional fraction), then optionally a UTC offset.
var isoPattern = regexp.MustCompile(
	`^(\d{4})-?(\d{2})-?(\d{2})` +
		`(?:.(\d{2})(?::?(\d{2})(?::?(\d{2})(?:[.,](\d+))?)?)?` +
		`(?:([+-])(\d{2})(?::?(\d{2})(?::?(\d{2}))?)?)?)?$`,
)

// parseISO parses text like `datetime.fromisoformat`, treating a value with no
// offset as local wall-clock time, and returns the instant. The second result
// is a Python-shaped error message when the text is not an instant.
func parseISO(text string) (time.Time, string) {
	match := isoPattern.FindStringSubmatch(text)
	if match == nil {
		return time.Time{}, fmt.Sprintf("Invalid isoformat string: %s", pyRepr(text))
	}
	year, _ := strconv.Atoi(match[1])
	month, _ := strconv.Atoi(match[2])
	day, _ := strconv.Atoi(match[3])
	hour, minute, second, nanos := 0, 0, 0, 0
	if match[4] != "" {
		hour, _ = strconv.Atoi(match[4])
		minute, _ = strconv.Atoi(match[5])
		second, _ = strconv.Atoi(match[6])
		if fraction := match[7]; fraction != "" {
			if len(fraction) > 6 {
				fraction = fraction[:6]
			}
			micros, _ := strconv.Atoi(fraction + strings.Repeat("0", 6-len(fraction)))
			nanos = micros * 1000
		}
	}
	if problem := dateProblem(year, month, day); problem != "" {
		return time.Time{}, problem
	}
	rollover := false
	if hour == 24 && minute == 0 && second == 0 && nanos == 0 {
		hour, rollover = 0, true
	}
	if hour > 23 || minute > 59 || second > 59 {
		return time.Time{}, fmt.Sprintf("Invalid isoformat string: %s", pyRepr(text))
	}
	location := time.Local
	if match[8] != "" {
		offsetHours, _ := strconv.Atoi(match[9])
		offsetMinutes, _ := strconv.Atoi(match[10])
		offsetSeconds, _ := strconv.Atoi(match[11])
		offset := offsetHours*3600 + offsetMinutes*60 + offsetSeconds
		if offsetHours > 23 || offsetMinutes > 59 || offsetSeconds > 59 {
			return time.Time{}, fmt.Sprintf("Invalid isoformat string: %s", pyRepr(text))
		}
		if match[8] == "-" {
			offset = -offset
		}
		location = time.FixedZone("", offset)
	}
	instant := time.Date(year, time.Month(month), day, hour, minute, second, nanos, location)
	if rollover {
		instant = instant.AddDate(0, 0, 1)
	}
	return instant, ""
}

// dateProblem is the `ValueError` text Python's `datetime(y, m, d)` raises.
func dateProblem(year, month, day int) string {
	switch {
	case year < 1:
		return fmt.Sprintf("year must be in 1..9999, not %d", year)
	case month < 1 || month > 12:
		return fmt.Sprintf("month must be in 1..12, not %d", month)
	case day < 1 || day > daysIn(year, time.Month(month)):
		return fmt.Sprintf("day %d must be in range 1..%d for month %d in year %d",
			day, daysIn(year, time.Month(month)), month, year)
	}
	return ""
}

func daysIn(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// parseSleepInstant is `datetime.fromisoformat(text.replace("Z", "+00:00"))`.
func parseSleepInstant(text string) (time.Time, bool) {
	instant, problem := parseISO(strings.ReplaceAll(text, "Z", "+00:00"))
	return instant, problem == ""
}

var (
	deferDateOnly    = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})$`)
	deferMidnightUTC = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})[T ]00:00(?::00(?:\.0+)?)?Z$`)
)

// parseDeferDate is `defer-date.py`'s `parse_defer_date`: the instant, or a
// reason when a value exists and cannot be read. Both empty means no defer.
func parseDeferDate(value string) (time.Time, bool, string) {
	text := strings.TrimSpace(strings.Trim(strings.TrimSpace(value), `'"`))
	if text == "" {
		return time.Time{}, false, ""
	}
	for _, pattern := range []*regexp.Regexp{deferDateOnly, deferMidnightUTC} {
		if match := pattern.FindStringSubmatch(text); match != nil {
			year, _ := strconv.Atoi(match[1])
			month, _ := strconv.Atoi(match[2])
			day, _ := strconv.Atoi(match[3])
			if problem := dateProblem(year, month, day); problem != "" {
				return time.Time{}, false, fmt.Sprintf(
					"defer_date %s is not a valid date: %s", pyRepr(text), problem)
			}
			return time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.Local), true, ""
		}
	}
	iso := text
	if strings.HasSuffix(text, "Z") || strings.HasSuffix(text, "z") {
		iso = text[:len(text)-1] + "+00:00"
	}
	instant, problem := parseISO(iso)
	if problem != "" {
		return time.Time{}, false, fmt.Sprintf(
			"defer_date %s is not an ISO date or datetime", pyRepr(text))
	}
	return instant, true, ""
}

var frontmatterKey = regexp.MustCompile(`^([A-Za-z_][\w-]*):\s*(.*)$`)

// frontmatterValue is `close-worker.py`'s flat `frontmatter()` reader for one
// key: not a YAML parser, the last occurrence wins, one layer of matching quotes
// is dropped. The empty string and false mean the key is absent.
func frontmatterValue(content, key string) (string, bool) {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return "", false
	}
	found := ""
	present := false
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "---" {
			break
		}
		match := frontmatterKey.FindStringSubmatch(line)
		if match == nil || match[1] != key {
			continue
		}
		value := strings.TrimSpace(match[2])
		if len(value) >= 2 && value[0] == value[len(value)-1] && (value[0] == '\'' || value[0] == '"') {
			value = value[1 : len(value)-1]
		}
		found, present = value, true
	}
	return found, present
}
