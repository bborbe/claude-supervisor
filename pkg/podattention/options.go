// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package podattention

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// DefaultAskTTLHours is the ask arm's default lifetime in hours.
const DefaultAskTTLHours = 24.0

// AskTTLEnv is the environment variable that overrides the ask arm's TTL.
const AskTTLEnv = "POD_ATTENTION_ASK_TTL_HOURS"

// Option is one answer option, in the shape the store accepts.
type Option struct {
	Label       string `json:"label"`
	Recommended bool   `json:"recommended"`
}

// BuildOptions returns the `options` list, or an error naming the bad input.
func BuildOptions(labels []string, recommended string) ([]Option, error) {
	options := make([]Option, 0, len(labels))
	for _, label := range labels {
		if strings.TrimSpace(label) == "" {
			return nil, fmt.Errorf("--option must not be empty")
		}
		options = append(options, Option{Label: label, Recommended: label == recommended})
	}
	if recommended != "" && !contains(labels, recommended) {
		return nil, fmt.Errorf("--recommend %s is not one of the --option labels", pyRepr(recommended))
	}
	return options, nil
}

// ValidateExpiresAt returns the caller's `--expires-at`, refused when it cannot be a
// usable deadline.
//
// ⚠️ **The already-past case is the one that matters.** The store removes an expired
// item on its first read, so a past deadline recreates the defect this whole member
// exists to avoid — a card accepted with a 201 and gone before anyone saw it.
//
// ⚠️ Mirrors `attention-ask.py`'s validator rather than re-deriving the rule, so the two
// arms cannot drift on what counts as a deadline.
func ValidateExpiresAt(raw string, now time.Time) (string, error) {
	parsed, ok := parseDeadline(raw)
	if !ok {
		return "", fmt.Errorf("--expires-at %s is not an RFC3339 timestamp.", pyRepr(raw))
	}
	if parsed.tzinfoMissing {
		return "", fmt.Errorf("--expires-at %s carries no timezone offset, so it cannot be "+
			"compared against the store's clock.", pyRepr(raw))
	}
	if !parsed.at.After(now) {
		return "", fmt.Errorf("--expires-at %s is already in the past, so the store would "+
			"remove the card on its first read.", pyRepr(raw))
	}
	return raw, nil
}

// deadline is a parsed `--expires-at`.
type deadline struct {
	at            time.Time
	tzinfoMissing bool
}

// parseDeadline parses the spellings Python's `datetime.fromisoformat` accepts here.
//
// ⚠️ **A naive value parses and is then REFUSED, not rejected as unparseable** — the two
// produce different messages, and "carries no timezone offset" is the one that tells a
// caller what to fix.
func parseDeadline(raw string) (deadline, bool) {
	normalised := strings.Replace(raw, "Z", "+00:00", 1)
	for _, layout := range []string{
		"2006-01-02T15:04:05.999999999-07:00",
		"2006-01-02T15:04:05-07:00",
	} {
		if at, err := time.Parse(layout, normalised); err == nil {
			return deadline{at: at}, true
		}
	}
	for _, layout := range []string{
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02",
	} {
		if at, err := time.Parse(layout, raw); err == nil {
			return deadline{at: at, tzinfoMissing: true}, true
		}
	}
	return deadline{}, false
}

// AskTTLSeconds is the ask arm's TTL in seconds, from the environment value.
//
// ⚠️ **`raw` is passed in, not read here**, so the refusal is testable without touching
// the process environment. The error text still names `POD_ATTENTION_ASK_TTL_HOURS`,
// because that is what the operator typed.
func AskTTLSeconds(raw string) (float64, error) {
	if raw == "" {
		return DefaultAskTTLHours * 3600.0, nil
	}
	hours, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("%s %s is not a number.", AskTTLEnv, pyRepr(raw))
	}
	if !(hours > 0 && hours < math.Inf(1)) {
		return 0, fmt.Errorf("%s %s must be a positive, finite number of hours; a "+
			"non-positive value yields an `expires_at` of now, which the store removes on "+
			"its first read.", AskTTLEnv, pyRepr(raw))
	}
	return hours * 3600.0, nil
}

// ExpiresAtOrDefault is the `expires_at` to send: the caller's, or now + defaultSeconds.
//
// ⚠️ **Every posting arm must call this**, because `owner:` cards are exempt from the
// store's liveness prune and this is the only bound they get. The two arms pass different
// windows on purpose: `gate` passes its own `--timeout`, so the card lives exactly as long
// as the pod is willing to wait, and `ask` passes a TTL, because that arm returns
// immediately and the operator answers later.
func ExpiresAtOrDefault(raw string, defaultSeconds float64, now time.Time) (string, error) {
	if raw != "" {
		return ValidateExpiresAt(raw, now)
	}
	return formatPythonISO(now.Add(time.Duration(defaultSeconds * float64(time.Second)))), nil
}

// formatPythonISO renders an instant the way Python's `datetime.isoformat()` does.
//
// ⚠️ **Microseconds are printed as exactly six digits when non-zero and OMITTED when
// zero.** Go's `999999` trims trailing zeros (`.5` where Python writes `.500000`) and a
// fixed `.000000` prints a fraction Python never emits. Both spellings reach the store's
// parser, but the parity fixture compares the string, so the difference is a diff.
func formatPythonISO(at time.Time) string {
	at = at.UTC()
	if at.Nanosecond() == 0 {
		return at.Format("2006-01-02T15:04:05-07:00")
	}
	return at.Format("2006-01-02T15:04:05.000000-07:00")
}
