// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreadingsgate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

// pyError is a Python-shaped failure: the class name the script's `refused: {type(exc).__name__}:
// {exc}` line prints, and the exception's message. Every failure path in the Python is a
// Python exception, so every Go failure carries the same two pieces.
type pyError struct {
	Class string
	Msg   string
}

func (e *pyError) Error() string { return e.Msg }

// pyOSError converts a Go filesystem error into the Python OSError class and message
// (`[Errno N] strerror: '<path>'`) the script prints. `path` is the path Python passed to
// the failing call; the Go error's own path can differ (e.g. MkdirAll's ENOTDIR).
func pyOSError(err error, path string) *pyError {
	class := "OSError"
	code := 0
	message := err.Error()
	if errno, ok := errors.AsType[syscall.Errno](err); ok {
		code = int(errno)
		message = errno.Error()
		switch errno {
		case syscall.ENOENT:
			class, message = "FileNotFoundError", "No such file or directory"
		case syscall.EACCES, syscall.EPERM:
			class, message = "PermissionError", "Permission denied"
		case syscall.EISDIR:
			class, message = "IsADirectoryError", "Is a directory"
		case syscall.EEXIST:
			class, message = "FileExistsError", "File exists"
		case syscall.ENOTDIR:
			class, message = "NotADirectoryError", "Not a directory"
		case syscall.EROFS:
			message = "Read-only file system"
		case syscall.ENOSPC:
			message = "No space left on device"
		}
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) && path == "" {
		path = pathErr.Path
	}
	return &pyError{
		Class: class,
		Msg:   fmt.Sprintf("[Errno %d] %s: '%s'", code, message, path),
	}
}

// pythonErrorName renders `refused: {type}: {msg}` for a collected failure.
func pythonErrorName(err error) string {
	if py, ok := errors.AsType[*pyError](err); ok {
		return py.Class + ": " + py.Msg
	}
	return "RuntimeError: " + err.Error()
}

// encodeCompactJSON encodes a value as Python's `json.dumps` does for the child pipes:
// UTF-8 preserved (no HTML escaping) and no trailing newline.
func encodeCompactJSON(value any) (string, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buffer.String(), "\n"), nil
}

// pythonSplitLines mirrors `str.splitlines()`: universal line boundaries, no trailing
// empty element for a trailing newline.
func pythonSplitLines(text string) []string {
	if text == "" {
		return []string{}
	}
	lines := []string{}
	start := 0
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if isPythonLineBreak(r) {
			lines = append(lines, text[start:i])
			i += size
			if r == '\r' && i < len(text) && text[i] == '\n' {
				i++
			}
			start = i
			continue
		}
		i += size
	}
	if start < len(text) {
		lines = append(lines, text[start:])
	}
	return lines
}

func isPythonLineBreak(r rune) bool {
	switch r {
	case '\n', '\r', '\v', '\f', '\x1c', '\x1d', '\x1e', '\u0085', '\u2028', '\u2029':
		return true
	}
	return false
}

// churnFMKeys are frontmatter keys whose value churns on every write without changing
// any reading.
var churnFMKeys = map[string]bool{
	"metrics_sessions": true,
	"progress_hash":    true,
	"updated":          true,
	"last_updated":     true,
}

// taskChurnKeys additionally drops a TASK's `defer_date` — noise for the skippable
// readings; a GOAL's defer stays hashed on the page term.
var taskChurnKeys = map[string]bool{
	"metrics_sessions": true,
	"progress_hash":    true,
	"updated":          true,
	"last_updated":     true,
	"defer_date":       true,
}

var fmFenceRe = regexp.MustCompile(`(?s)\A---\n(.*?)\n---`)

// splitFrontmatter mirrors `_split_frontmatter`: the page's frontmatter block, or nil.
func splitFrontmatter(text string) *string {
	match := fmFenceRe.FindStringSubmatch(text)
	if match == nil {
		return nil
	}
	block := match[1]
	return &block
}

// digestOf mirrors `digest_of`: a pure function over the term list — no clock, no
// filesystem.
func digestOf(terms []string) string {
	sorted := append([]string(nil), terms...)
	sort.Strings(sorted)
	hash := sha256.New()
	for _, term := range sorted {
		_, _ = hash.Write([]byte(term))
		_, _ = hash.Write([]byte("\n"))
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// stripChurn mirrors `_strip_churn`: drop the frontmatter keys that churn on every
// write, keeping the rest verbatim. `metrics_sessions` is a multi-line block: its
// continuation lines are indented (or start `- `), so a key change ends the block.
func stripChurn(fm string, keys map[string]bool) string {
	out := make([]string, 0)
	skipping := false
	for _, line := range pythonSplitLines(fm) {
		first, _ := utf8.DecodeRuneInString(line)
		if line != "" && !unicode.IsSpace(first) {
			key := strings.TrimSpace(strings.SplitN(line, ":", 2)[0])
			skipping = keys[key]
			if skipping {
				continue
			}
			out = append(out, line)
		} else if skipping {
			continue
		} else {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// section mirrors `_section`: the body of one `## <heading>` section, up to the next
// `## ` or EOF.
func section(text, heading string) string {
	lines := pythonSplitLines(text)
	start := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == "## "+heading {
			start = i + 1
			break
		}
	}
	if start < 0 {
		return ""
	}
	body := make([]string, 0)
	for _, line := range lines[start:] {
		if strings.HasPrefix(line, "## ") {
			break
		}
		body = append(body, line)
	}
	return strings.Join(body, "\n")
}

var (
	isoDatePrefix = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}`)
	isoDateTime   = regexp.MustCompile(
		`^(\d{4})-(\d{2})-(\d{2})[Tt ](\d{2}):(\d{2})(?::(\d{2})(?:\.(\d+))?)?` +
			`(Z|z|[+-]\d{2}:?\d{2}|[+-]\d{2})?$`,
	)
)

// parseDT mirrors `_parse_dt`: an ISO date or timestamp to an aware UTC time, or nil.
// An offset-less timestamp is assumed UTC — the vault writes local-offset timestamps,
// but a date-only or a bare `created_date` carries none.
func parseDT(raw string) *time.Time {
	value := strings.TrimSpace(raw)
	value = strings.Trim(value, `'"`)
	if value == "" {
		return nil
	}
	if !isoDatePrefix.MatchString(value) {
		return nil
	}
	if len(value) == 10 {
		t, err := time.ParseInLocation("2006-01-02", value, time.UTC)
		if err != nil || t.Year() < 1 {
			return nil
		}
		return &t
	}
	match := isoDateTime.FindStringSubmatch(strings.ReplaceAll(value, "Z", "+00:00"))
	if match == nil {
		// Python's fromisoformat accepts Z natively on 3.11+; the replace above mirrors
		// the script's own `.replace("Z", "+00:00")`.
		match = isoDateTime.FindStringSubmatch(value)
	}
	if match == nil {
		return nil
	}
	return buildISOTime(match)
}

func buildISOTime(match []string) *time.Time {
	year, _ := strconv.Atoi(match[1])
	month, _ := strconv.Atoi(match[2])
	day, _ := strconv.Atoi(match[3])
	hour, _ := strconv.Atoi(match[4])
	minute, _ := strconv.Atoi(match[5])
	second := 0
	if match[6] != "" {
		second, _ = strconv.Atoi(match[6])
	}
	// Python's datetime.fromisoformat rejects out-of-range fields; time.Date would
	// silently normalise them (Feb 30 -> Mar 2, hour 25 -> next day), so validate first.
	if year < 1 || year > 9999 || !validCalendarDate(year, month, day) ||
		hour > 23 || minute > 59 || second > 59 {
		return nil
	}
	nanos := 0
	if match[7] != "" {
		fraction := match[7]
		if len(fraction) > 9 {
			fraction = fraction[:9]
		}
		fraction += strings.Repeat("0", 9-len(fraction))
		nanos, _ = strconv.Atoi(fraction)
	}
	loc := time.UTC
	offset := match[8]
	if offset != "" && offset != "Z" && offset != "z" {
		normalized := offset
		switch len(normalized) {
		case 3:
			normalized += ":00"
		case 5:
			normalized = normalized[:3] + ":" + normalized[3:]
		}
		sign := 1
		if normalized[0] == '-' {
			sign = -1
		}
		oh, _ := strconv.Atoi(normalized[1:3])
		om, _ := strconv.Atoi(normalized[4:6])
		if oh > 23 || om > 59 {
			return nil
		}
		loc = time.FixedZone("", sign*(oh*3600+om*60))
	}
	t := time.Date(year, time.Month(month), day, hour, minute, second, nanos, loc)
	return &t
}

// validCalendarDate reports whether year-month-day is a real calendar date.
func validCalendarDate(year, month, day int) bool {
	if month < 1 || month > 12 || day < 1 {
		return false
	}
	last := time.Date(year, time.Month(month)+1, 0, 0, 0, 0, 0, time.UTC).Day()
	return day <= last
}

// pythonISOFormat renders a time like Python's `datetime.isoformat()`: microseconds only
// when non-zero, and an offset with a colon (`+00:00`).
func pythonISOFormat(t time.Time) string {
	base := t.Format("2006-01-02T15:04:05")
	if micro := t.Nanosecond() / 1000; micro != 0 {
		base += fmt.Sprintf(".%06d", micro)
	}
	_, offset := t.Zone()
	sign := "+"
	if offset < 0 {
		sign = "-"
		offset = -offset
	}
	return fmt.Sprintf("%s%s%02d:%02d", base, sign, offset/3600, (offset%3600)/60)
}

// pythonStr renders a decoded JSON value the way Python's f-string does: `None` for
// null, `True`/`False` for booleans, `6` for an integral number.
func pythonStr(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case string:
		return typed
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case json.Number:
		return typed.String()
	case float64:
		// Python's str(float) keeps the .0 on an integral float and uses the shortest
		// round-trip form otherwise.
		if typed == math.Trunc(typed) && math.Abs(typed) < 1e16 {
			return strconv.FormatFloat(typed, 'f', 1, 64)
		}
		return strconv.FormatFloat(typed, 'g', -1, 64)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	default:
		return fmt.Sprint(typed)
	}
}

// pythonMakedirs mirrors `os.makedirs(path, exist_ok=True)`: recursive mkdir whose
// failure on an existing non-directory is FileExistsError naming `path` (Go's
// os.MkdirAll returns ENOTDIR there instead).
func pythonMakedirs(path string) error {
	if path == "" {
		return nil
	}
	info, err := os.Stat(path)
	if err == nil {
		if info.IsDir() {
			return nil
		}
		return &pyError{
			Class: "FileExistsError",
			Msg:   fmt.Sprintf("[Errno 17] File exists: '%s'", path),
		}
	}
	parent := filepath.Dir(path)
	if parent != path {
		// Python's os.makedirs recurses only when the parent does not exist; an
		// ancestor that is a file is left to the mkdir below, which yields
		// NotADirectoryError naming `path` (not FileExistsError naming the parent).
		if _, statErr := os.Stat(parent); statErr != nil {
			if err := pythonMakedirs(parent); err != nil {
				return err
			}
		}
	}
	if err := os.Mkdir(path, 0o777); err != nil { //nolint:gosec // Python's os.makedirs default mode (masked by umask)
		if info, statErr := os.Stat(path); statErr == nil && info.IsDir() {
			return nil
		}
		return pyOSError(err, path)
	}
	return nil
}
