// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package attentionaskpost ports the dependency-free input and validation half of
// `scripts/attention-ask.py`'s `post` verb. Slice 1 of six; helpers that call into
// the guard chain, transport or sibling bridge are deliberately absent.
package attentionaskpost

import (
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	// MaxAskTTLHours bounds the TTL. The Python's `MAX_ASK_TTL_HOURS`.
	MaxAskTTLHours = 24 * 365

	// DefaultAskTTLHours is the TTL when the environment does not set one.
	DefaultAskTTLHours = 24

	// askTTLEnv is the environment variable read on the posting path.
	askTTLEnv = "ATTENTION_ASK_TTL_HOURS"

	// sessionIDEnv is what Claude Code exports into any Bash a session runs.
	sessionIDEnv = "CLAUDE_CODE_SESSION_ID"
)

// ConfigRefusedError is the `_ConfigRefused` class: the runner prints
// `REFUSED: <message>` to STDOUT and exits 2.
//
// ⚠️ Distinct from SubjectPageError on purpose: the two differ in stream and exit
// code, and conflating them makes a bad argument read as a dead store.
type ConfigRefusedError struct {
	Message string
}

func (e ConfigRefusedError) Error() string { return e.Message }

// SubjectPageError is the `subject_of` `SystemExit` class: its message ALREADY
// carries the `REFUSED: ` prefix; the runner prints it to STDERR and exits 1.
// ⚠️ The prefix lives in the message, not the runner — one shared printer would
// double it here.
type SubjectPageError struct {
	Message string
}

func (e SubjectPageError) Error() string { return e.Message }

// Option is one entry of the store's `options` list.
type Option struct {
	Label       string `json:"label"`
	Recommended bool   `json:"recommended"`
}

// Subject is the store's `subject` object, parsed from `--subject-page`.
type Subject struct {
	Kind  string `json:"kind"`
	Vault string `json:"vault"`
	Name  string `json:"name"`
}

// PositiveFloatEnv reads a positive, finite float from the environment; unset OR
// empty means def.
//
// ⚠️ Empty is not hypothetical — `VAR= cmd` is what an unset shell variable expands
// to, and a bare `ATTENTION_ASK_TTL_HOURS=` must not be an error.
// ⚠️ A present-but-unusable value is refused by name rather than defaulted: `nan`,
// `inf` and `<= 0` PARSE, and a non-positive TTL yields an `expires_at` of now.
func PositiveFloatEnv(name string, def, max float64) (float64, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def, nil
	}
	// ⚠️ Go's ParseFloat accepts hex-float syntax ("0x1p-2") that Python's float()
	// refuses. Without this guard a value Python rejects would be accepted here and
	// change the refusal into a silent post.
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || isHexFloat(raw) || math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 || value > max {
		return 0, ConfigRefusedError{Message: fmt.Sprintf(
			"%s=%s is not a number in (0, %v]. Unset it to use the default (%v), "+
				"or give a value in that range.",
			name, pythonRepr(raw), max, def,
		)}
	}
	return value, nil
}

// AskTTLHours is the TTL to apply: the environment when set, else the default.
//
// Kept a function so the environment is read on the posting path rather than at
// import — a bad value must not take down a verb that never reads it.
func AskTTLHours() (float64, error) {
	return PositiveFloatEnv(askTTLEnv, DefaultAskTTLHours, MaxAskTTLHours)
}

// ExpiresAtOrDefault is the `expires_at` to send: the caller's, or now + the TTL.
// ⚠️ A DEFAULT, not an absent field — the schema reads absent as "no bound", so every
// card would go out unbounded.
func ExpiresAtOrDefault(raw string, now time.Time) (string, error) {
	if raw != "" {
		return ValidatedExpiresAt(raw, now)
	}
	ttl, err := AskTTLHours()
	if err != nil {
		return "", err
	}
	deadline := now.Add(time.Duration(ttl * float64(time.Hour)))
	// ⚠️ Python's isoformat() omits the fraction when microseconds are zero and
	// always prints six digits otherwise; Go's ".999999" would trim trailing zeros
	// and diverge on both shapes.
	if deadline.Nanosecond()/1000 == 0 {
		return deadline.Format("2006-01-02T15:04:05-07:00"), nil
	}
	return deadline.Format("2006-01-02T15:04:05.000000-07:00"), nil
}

// isHexFloat reports whether raw carries Go's hex-float prefix, which Python refuses.
func isHexFloat(raw string) bool {
	trimmed := strings.TrimLeft(raw, "+-")
	return strings.HasPrefix(trimmed, "0x") || strings.HasPrefix(trimmed, "0X")
}

// ValidatedExpiresAt is the caller's `--expires-at`, refused when it cannot be a usable
// deadline.
// ⚠️ The FLAG path needs the same guard as the environment path: bounding one and not
// the other is the asymmetry. A deadline in the past is removed by the store on the
// first read, so the card vanishes after a `201`.
func ValidatedExpiresAt(raw string, now time.Time) (string, error) {
	// ⚠️ Python's `fromisoformat` is broader than RFC3339: space separator, comma
	// decimal mark, offset without minutes (`+00`) or colon (`+0000`), the basic
	// `20261215T120000` form and ISO week dates. A bare RFC3339 parse would refuse
	// those as "not an RFC3339 timestamp" where Python accepted and posted them.
	normalized := strings.ReplaceAll(strings.ReplaceAll(raw, "Z", "+00:00"), " ", "T")
	normalized = strings.ReplaceAll(normalized, ",", ".")

	parsed, ok := parseISOWithOffset(normalized)
	if !ok {
		// ⚠️ Python's `fromisoformat` accepts a naive timestamp, so the "no timezone
		// offset" refusal is reachable there and must stay reachable here. Go's
		// offset-bearing layouts reject it outright, so the naive forms are probed
		// separately before the value is called unparseable — otherwise one Python
		// refusal class disappears.
		if isNaiveISO(normalized) {
			return "", ConfigRefusedError{Message: fmt.Sprintf(
				"--expires-at %s carries no timezone offset, so it cannot be compared "+
					"against the store's clock.", pythonRepr(raw),
			)}
		}
		return "", ConfigRefusedError{Message: fmt.Sprintf(
			"--expires-at %s is not an RFC3339 timestamp.", pythonRepr(raw),
		)}
	}
	if !parsed.After(now) {
		return "", ConfigRefusedError{Message: fmt.Sprintf(
			"--expires-at %s is already in the past, so the store would remove the "+
				"card on its first read.", pythonRepr(raw),
		)}
	}
	return raw, nil
}

// parseISOWithOffset tries every offset-bearing layout `fromisoformat` accepts.
func parseISOWithOffset(normalized string) (time.Time, bool) {
	for _, layout := range []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999999-0700",
		"2006-01-02T15:04:05.999999999-07",
		"2006-01-02T15:04-07:00",
		"2006-01-02T15:04-0700",
		"2006-01-02T15:04-07",
		"2006-01-02T15-07:00",
		"2006-01-02T15-0700",
		"2006-01-02T15-07",
		"20060102T150405.999999999-0700",
		"20060102T150405.999999999-07",
	} {
		if parsed, err := time.Parse(layout, normalized); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

// isNaiveISO reports whether the value is a timestamp `fromisoformat` parses but which
// carries no offset — the "carries no timezone offset" refusal class.
func isNaiveISO(normalized string) bool {
	for _, layout := range []string{
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04",
		"2006-01-02T15",
		"2006-01-02",
		"20060102T150405.999999999",
		"20060102",
	} {
		if _, err := time.Parse(layout, normalized); err == nil {
			return true
		}
	}
	// ISO week date, e.g. 2026-W51-2. Go has no layout for it.
	// ⚠️ Range-checked: Python rejects week 54/00 and day 8/0, so a digit-only probe
	// would call an invalid week date a valid naive timestamp.
	if len(normalized) == 10 && normalized[4] == '-' && normalized[5] == 'W' &&
		normalized[8] == '-' {
		week, weekErr := strconv.Atoi(normalized[6:8])
		day, dayErr := strconv.Atoi(normalized[9:10])
		if _, err := strconv.Atoi(normalized[0:4]); err == nil &&
			weekErr == nil && dayErr == nil &&
			week >= 1 && week <= 53 && day >= 1 && day <= 7 {
			return true
		}
	}
	return false
}

// OptionLabels extracts the labels from a decoded options list.
func OptionLabels(options []Option) []string {
	labels := make([]string, 0, len(options))
	for _, option := range options {
		labels = append(labels, option.Label)
	}
	return labels
}

// BuildOptions returns the `options` list, or refuses naming the bad input. The store
// enforces the same rules, but checking here costs no round trip.
func BuildOptions(labels []string, recommended string) ([]Option, error) {
	options := make([]Option, 0, len(labels))
	for _, label := range labels {
		if strings.TrimSpace(label) == "" {
			return nil, ConfigRefusedError{Message: "--option must not be empty"}
		}
		options = append(options, Option{Label: label, Recommended: label == recommended})
	}
	if recommended != "" {
		if !slices.Contains(labels, recommended) {
			return nil, ConfigRefusedError{Message: fmt.Sprintf(
				"--recommend %s is not one of the --option labels", pythonRepr(recommended),
			)}
		}
	}
	return options, nil
}

// SubjectOf parses `--subject-page kind:vault:name` into the store's `subject` object.
// ⚠️ Split from the LEFT with a limit of 3, so a page title's own colons stay intact
// ("Re: the 2026-12-09 probe"). An empty value means the card is about itself.
func SubjectOf(value string) (*Subject, error) {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return nil, nil
	}
	parts := strings.SplitN(raw, ":", 3)
	if len(parts) != 3 || !allNonEmpty(parts) {
		return nil, SubjectPageError{Message: fmt.Sprintf(
			`REFUSED: --subject-page "%s" is not kind:vault:name`, escapeControl(raw),
		)}
	}
	return &Subject{
		Kind:  strings.TrimSpace(parts[0]),
		Vault: strings.TrimSpace(parts[1]),
		Name:  strings.TrimSpace(parts[2]),
	}, nil
}

// allNonEmpty reports whether every part has content once trimmed.
func allNonEmpty(parts []string) bool {
	for _, part := range parts {
		if strings.TrimSpace(part) == "" {
			return false
		}
	}
	return true
}

// ResolvedSessionID is the session id of whoever is running this arm, or "". "" is a
// real case — a spawned child is deliberately stripped of the variable.
func ResolvedSessionID(environ map[string]string) string {
	return environ[sessionIDEnv]
}

// pythonRepr renders a string the way CPython's `repr` does: single-quoted, switching
// to double quotes when the value contains a single quote and no double quote.
// ⚠️ The refusal text is compared byte-for-byte against captured Python output;
// `%q` would emit double quotes and diverge.
// escapeControl escapes characters that would break the line-oriented refusal output.
// Python inserts the value raw, but a newline would emit a second stdout line that a
// line-grepping caller could read as a token.
func escapeControl(value string) string {
	var b strings.Builder
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			fmt.Fprintf(&b, `\x%02x`, r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func pythonRepr(value string) string {
	quote := "'"
	if strings.Contains(value, "'") && !strings.Contains(value, `"`) {
		quote = `"`
	}
	var b strings.Builder
	b.WriteString(quote)
	for _, r := range value {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case r == rune(quote[0]):
			b.WriteByte('\\')
			b.WriteString(quote)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case !unicode.IsPrint(r):
			// CPython escapes every non-printable rune, not only ASCII control codes.
			switch {
			case r <= 0xFF:
				fmt.Fprintf(&b, `\x%02x`, r)
			case r <= 0xFFFF:
				fmt.Fprintf(&b, `\u%04x`, r)
			default:
				fmt.Fprintf(&b, `\U%08x`, r)
			}
		default:
			b.WriteRune(r)
		}
	}
	b.WriteString(quote)
	return b.String()
}
