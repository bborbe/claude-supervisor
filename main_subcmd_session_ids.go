// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/sessionids"
)

// `claude-wrapper session-ids` — a task page's session-id set, read by FIELD, with
// a refusal when a `task_identifier` reaches it. Registered through the shared
// dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("session-ids", func(argv []string) int {
		return runSessionIDs(argv, os.Stdout, os.Stderr)
	})
}

// runSessionIDs is `session-ids (--task F | --frontmatter F) [--owns SID]` and the
// refused `--shape`.
//
// ⚠️ `--task` and `--frontmatter` are read with `isSet`, never truthiness: the
// per-task loop this command is written for expands an unset shell variable to an
// EMPTY argument, and `task or frontmatter` would turn that into "no path given"
// rather than "an empty path was given" — two different verdicts, and only the
// second tells the caller its shell lost the value.
func runSessionIDs(argv []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("session-ids", flag.ContinueOnError)
	flags.SetOutput(errOut)
	task := flags.String("task", "", "a task file; its id set is printed")
	frontmatter := flags.String("frontmatter", "",
		"any file carrying frontmatter (the same read)")
	// Registered but never read: `--shape` takes a value so that `--shape <anything>`
	// parses, and the refusal is keyed on the flag being PRESENT rather than on its
	// value. A missing flag is a usage error; a present one is the prohibited mode.
	flags.String("shape", "", "REFUSED — the prohibited extraction mode")
	owns := flags.String("owns", "",
		"with --task: does that page's frontmatter id set name this session?")

	if err := flags.Parse(argv); err != nil {
		return sessionids.ExitUnreadable
	}

	set := make(map[string]bool, 4)
	flags.Visit(func(visited *flag.Flag) { set[visited.Name] = true })

	if set["shape"] {
		fmt.Fprintln(errOut, "REJECTED: --shape is the prohibited extraction mode. A bare-uuid "+
			"shape match sweeps in `task_identifier` — a uuid of exactly the same shape — "+
			"giving a task with no session a phantom owner. Read by field: "+
			sessionids.FieldClaudeSessionID+", metrics_sessions[].session_id.")
		return sessionids.ExitRejected
	}
	if set["task"] && set["frontmatter"] {
		fmt.Fprintln(errOut, "UNREADABLE: --task and --frontmatter are mutually exclusive — "+
			"pass the one whose file you mean.")
		return sessionids.ExitUnreadable
	}
	if !set["task"] && !set["frontmatter"] {
		fmt.Fprintln(errOut, "UNREADABLE: pass --task <file> or --frontmatter <file>.")
		return sessionids.ExitUnreadable
	}

	path := *task
	if !set["task"] {
		path = *frontmatter
	}
	if path == "" {
		fmt.Fprintln(errOut, "UNREADABLE: empty path — pass a task file. An unset shell "+
			"variable expands to an empty argument, which names no file.")
		return sessionids.ExitUnreadable
	}

	ids, refusal, err := sessionids.ReadIDs(path)
	if err != nil {
		// ⚠️ The Python wrote `cannot read <path>: [Errno 2] No such file or
		// directory: '<path>'`. `[Errno N]` is the interpreter's own formatting and
		// is not reproducible from Go, so the port keeps the message's SHAPE and
		// lets the OS text differ — the one documented deviation for this member.
		message := err.Error()
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			message = "cannot read " + path + ": " + pathErr.Err.Error()
		}
		fmt.Fprintln(errOut, "UNREADABLE: "+message)
		return sessionids.ExitUnreadable
	}
	if refusal != "" {
		fmt.Fprintln(errOut, refusal)
		return sessionids.ExitRejected
	}

	if set["owns"] {
		// The reap join's guard. `--frontmatter` is refused here rather than
		// silently accepted: the guard's question is whether the PAGE owns the
		// session, and a file carrying no task identity is not that page.
		if !set["task"] {
			fmt.Fprintln(errOut, "UNREADABLE: --owns needs --task <file> — the guard asks "+
				"whether a TASK PAGE owns a session, so the page must be named as a task.")
			return sessionids.ExitUnreadable
		}
		want := strings.ToLower(strings.Trim(strings.TrimSpace(*owns), `'"`))
		for _, id := range ids {
			if strings.ToLower(strings.Trim(strings.TrimSpace(id), `'"`)) == want {
				fmt.Fprintln(out, "OWNS")
				return sessionids.ExitOK
			}
		}
		stamp := "(none)"
		if len(ids) > 0 {
			stamp = strings.Join(ids, " ")
		}
		fmt.Fprintf(out, "NOT-OWNS page-stamp=%s session=%s\n", stamp, strings.TrimSpace(*owns))
		return sessionids.ExitNotOwns
	}

	for _, id := range ids {
		fmt.Fprintln(out, id)
	}
	return sessionids.ExitOK
}
