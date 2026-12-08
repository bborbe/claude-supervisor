// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package criteriagate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"
)

// Exit codes, exactly the Python's.
const (
	// ExitOK is a decision printed.
	ExitOK = 0
	// ExitMalformed is a bad payload or a bad invocation.
	ExitMalformed = 2
)

// RunCLI is the `claude-wrapper criterion-gate` entry point.
//
// It reads the payload from stdin, writes the decision to stdout, and returns the
// process exit code. Diagnostics go to stderr only, so a caller that pipes stdout
// into a JSON parser never sees them.
func RunCLI(stdin io.Reader, stdout, stderr io.Writer, args []string) int {
	if len(args) != 1 || args[0] != "decide" {
		fmt.Fprintln(stderr, "criterion-gate:", ErrUsage)
		return ExitMalformed
	}
	body, err := io.ReadAll(stdin)
	if err != nil {
		fmt.Fprintln(stderr, "criterion-gate: read stdin failed:", err)
		return ExitMalformed
	}
	payload, err := decodePayload(body)
	if err != nil {
		fmt.Fprintln(stderr, "criterion-gate:", err)
		return ExitMalformed
	}
	out, err := Decide(payload)
	if err != nil {
		fmt.Fprintln(stderr, "criterion-gate:", err)
		return ExitMalformed
	}
	if err := writeOutput(stdout, out); err != nil {
		fmt.Fprintln(stderr, "criterion-gate: write stdout failed:", err)
		return ExitMalformed
	}
	return ExitOK
}

// decodePayload validates the three required keys by PRESENCE, then decodes.
//
// Presence and not emptiness is the Python's rule: a payload carrying `"goal": ""`
// is valid there, and a null value is what it refuses.
func decodePayload(body []byte) (Input, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return Input{}, fmt.Errorf("stdin is not JSON: %w", err)
	}
	if raw == nil {
		return Input{}, ErrNotObject
	}
	// Presence, not emptiness: the Python checks `key not in p`. `goal` may be null
	// there — it renders as "None" in a reason — so only `goal_text` and `rows` are
	// refused when null, because those two raise inside the Python and exit 2.
	if _, ok := raw["goal"]; !ok {
		return Input{}, ErrMissingGoal
	}
	for _, key := range []struct {
		name string
		err  error
	}{
		{"goal_text", ErrMissingGoalText},
		{"rows", ErrMissingRows},
	} {
		value, ok := raw[key.name]
		if !ok || string(bytes.TrimSpace(value)) == "null" {
			return Input{}, key.err
		}
	}
	var in Input
	if err := json.Unmarshal(body, &in); err != nil {
		return Input{}, fmt.Errorf("malformed payload entry: %w", err)
	}
	return in, nil
}

// writeOutput renders the decision byte-for-byte as the Python's
// `json.dump(result, stdout, indent=1)` followed by one newline.
//
// Two Python details are load-bearing for parity and neither is Go's default:
// HTML characters are NOT escaped, and every non-ASCII rune is written as a
// `\uXXXX` escape (Python's `ensure_ascii=True`). A consumer that diffs this
// output against a Python-generated golden would otherwise see a false change.
func writeOutput(w io.Writer, out *Output) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(out); err != nil {
		return err
	}
	_, err := w.Write(escapeNonASCII(buf.Bytes()))
	return err
}

// escapeNonASCII rewrites everything outside the printable ASCII range as
// Python's `ensure_ascii=True` does.
//
// DEL (0x7f) is in scope and non-obvious: Go's encoder emits it literally, while
// Python escapes it as `\u007f`. Control characters below 0x20 never reach here —
// `encoding/json` has already escaped them into backslash sequences.
func escapeNonASCII(in []byte) []byte {
	var out strings.Builder
	out.Grow(len(in))
	for _, r := range string(in) {
		// Below 0x7f is written raw — including the newlines and spaces the
		// indentation is made of, which are STRUCTURE and must not be escaped.
		if r < 0x7F {
			out.WriteRune(r)
			continue
		}
		if r > 0xFFFF {
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&out, `\u%04x\u%04x`, hi, lo)
			continue
		}
		fmt.Fprintf(&out, `\u%04x`, r)
	}
	return []byte(out.String())
}
