// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// `claude-wrapper defer-date` — `defer-date.py`'s four public functions
// (`parse_defer_date`, `as_now`, `defer_state`, `display`) behind one verb, so a
// Python caller reaches the Go port without loading the script by path.
//
// The Python module has no `main()`: it was only ever loaded by path, so this
// argv contract is new surface rather than a port of one. The state vocabulary
// is the module's own — `deferred`, `due`, `none`, `invalid` — and an invalid
// value exits 0 carrying `state: "invalid"`, because "unreadable date" is a
// normal answer here, not a usage error.
func init() {
	registerSubcommand("defer-date", func(argv []string) int {
		return runDeferDate(argv, os.Stdout, os.Stderr)
	})
}

// deferDateResult is the JSON shape a caller parses. `instant` and `display` are
// omitted when the value does not parse, so a caller can tell "absent" from
// "empty" the way the Python's `None` return does.
type deferDateResult struct {
	State   string `json:"state"`
	Instant string `json:"instant,omitempty"`
	Display string `json:"display,omitempty"`
	Error   string `json:"error,omitempty"`
}

// runDeferDate dispatches one invocation: `defer-date <value> [--now <instant>] [--json]`.
func runDeferDate(argv []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("defer-date", flag.ContinueOnError)
	fs.SetOutput(errOut)
	nowFlag := fs.String("now", "", "reference instant; defaults to the current time")
	asJSON := fs.Bool("json", false, "emit one JSON object instead of plain text")
	batch := fs.Bool("batch", false, "read newline-delimited JSON requests from stdin")

	// `flag` stops at the first non-flag token, so `defer-date 2026-10-28 --json`
	// would leave `--json` unparsed and report a usage error. Callers write the
	// value first (that is the natural reading of `defer-date <value> --json`), so
	// the flags are hoisted in front of it before parsing.
	if err := fs.Parse(flagsFirst(argv, "--now")); err != nil {
		return 2
	}
	if *batch {
		return runDeferDateBatch(os.Stdin, out, errOut)
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(errOut, "usage: claude-wrapper defer-date <value> [--now <instant>] [--json]")
		return 2
	}

	ctx := context.Background()
	now, err := resolveDeferNow(ctx, *nowFlag)
	if err != nil {
		fmt.Fprintf(errOut, "defer-date: %v\n", err)
		return 2
	}

	state, instant, stateErr := pkg.DeferState(ctx, fs.Arg(0), now)
	result := deferDateResult{State: string(state)}
	switch {
	case stateErr != nil:
		result.Error = stateErr.Error()
	case !instant.IsZero():
		result.Instant = instant.Format(time.RFC3339)
		result.Display = pkg.Display(ctx, fs.Arg(0))
	}

	if *asJSON {
		if encodeErr := json.NewEncoder(out).Encode(result); encodeErr != nil {
			fmt.Fprintf(errOut, "defer-date: %v\n", encodeErr)
			return 1
		}
		return 0
	}

	fmt.Fprintln(out, result.State)
	return 0
}

// deferDateRequest is one line of a `--batch` stream. An empty `now` means the
// current time, resolved once per request so a stream spanning midnight still
// answers each row against its own clock reading.
type deferDateRequest struct {
	Value string `json:"value"`
	Now   string `json:"now"`
	// AsNow asks for `AsNow(value)` instead of a defer-state evaluation — the
	// caller is parsing its own `--now` argument, not a page's `defer_date`.
	AsNow bool `json:"as_now"`
	// Parse asks for `ParseDeferDate(value)` — the raw `(instant, reason)` the
	// Python exposes and `close-worker.py` uses, not the defer-state vocabulary.
	Parse bool `json:"parse"`
}

// deferParseResult is one `parse` answer: `ok` mirrors the Python's "did it parse",
// and `error` carries the reason when it did not.
type deferParseResult struct {
	OK      bool   `json:"ok"`
	Instant string `json:"instant,omitempty"`
	Error   string `json:"error,omitempty"`
}

// runDeferDateBatch evaluates every request on stdin and writes one result per
// line, preserving order.
func runDeferDateBatch(in io.Reader, out, errOut io.Writer) int {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	encoder := json.NewEncoder(out)
	ctx := context.Background()

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var request deferDateRequest
		if err := json.Unmarshal([]byte(line), &request); err != nil {
			fmt.Fprintf(errOut, "defer-date: %v\n", err)
			return 1
		}
		if request.Parse {
			parsed, ok, err := pkg.ParseDeferDate(ctx, request.Value)
			result := deferParseResult{OK: ok}
			switch {
			case err != nil:
				result.Error = err.Error()
			case ok:
				result.Instant = parsed.Format(time.RFC3339)
			}
			if err := encoder.Encode(result); err != nil {
				fmt.Fprintf(errOut, "defer-date: %v\n", err)
				return 1
			}
			continue
		}

		if request.AsNow {
			// An empty value is the caller's "now" — the Python's `as_now()` took no
			// argument for that case, so a caller repointed at this verb keeps it.
			instant := time.Now()
			if request.Value != "" {
				parsed, err := pkg.AsNow(ctx, request.Value)
				if err != nil {
					fmt.Fprintf(errOut, "defer-date: %v\n", err)
					return 2
				}
				instant = parsed
			}
			if err := encoder.Encode(deferDateResult{
				State:   string(pkg.DeferNone),
				Instant: instant.Format(time.RFC3339),
			}); err != nil {
				fmt.Fprintf(errOut, "defer-date: %v\n", err)
				return 1
			}
			continue
		}

		now, err := resolveDeferNow(ctx, request.Now)
		if err != nil {
			fmt.Fprintf(errOut, "defer-date: %v\n", err)
			return 2
		}
		state, instant, stateErr := pkg.DeferState(ctx, request.Value, now)
		result := deferDateResult{State: string(state)}
		switch {
		case stateErr != nil:
			result.Error = stateErr.Error()
		case !instant.IsZero():
			result.Instant = instant.Format(time.RFC3339)
			result.Display = pkg.Display(ctx, request.Value)
		}
		if err := encoder.Encode(result); err != nil {
			fmt.Fprintf(errOut, "defer-date: %v\n", err)
			return 1
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintf(errOut, "defer-date: %v\n", err)
		return 1
	}
	return 0
}

// flagsFirst moves every flag token ahead of the positional arguments, keeping a
// value-taking flag's value attached to it. It exists only because `flag.Parse`
// stops at the first non-flag token, and this verb's documented form puts the
// value first.
func flagsFirst(argv []string, valueFlags ...string) []string {
	takesValue := make(map[string]bool, len(valueFlags))
	for _, name := range valueFlags {
		takesValue[name] = true
	}

	flags := make([]string, 0, len(argv))
	positional := make([]string, 0, len(argv))
	for i := 0; i < len(argv); i++ {
		token := argv[i]
		if !strings.HasPrefix(token, "-") {
			positional = append(positional, token)
			continue
		}
		flags = append(flags, token)
		if takesValue[token] && i+1 < len(argv) {
			i++
			flags = append(flags, argv[i])
		}
	}
	return append(flags, positional...)
}

// resolveDeferNow turns the `--now` flag into the reference instant. An empty
// flag means "now", which is the only place this verb reads a clock — the
// package functions all take the instant as an argument.
func resolveDeferNow(ctx context.Context, value string) (time.Time, error) {
	if value == "" {
		return time.Now(), nil
	}
	return pkg.AsNow(ctx, value)
}
