// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/goalsdeclaration"
)

// `claude-wrapper goals-declaration` — the one `goals:` normaliser behind a verb, so the
// Python scripts that loaded `scripts/goals-declaration.py` by path reach
// `pkg/goalsdeclaration` instead.
func init() {
	registerSubcommand("goals-declaration", func(argv []string) int {
		return runGoalsDeclaration(argv, os.Stdin, os.Stdout, os.Stderr)
	})
}

// goalsDeclarationResult is one answer: the goal names the frontmatter's `goals:` declares.
type goalsDeclarationResult struct {
	Goals []string `json:"goals"`
}

// goalsDeclarationRequest is one line of a `--batch` stream.
type goalsDeclarationRequest struct {
	Frontmatter string `json:"frontmatter"`
}

// runGoalsDeclaration is `goals-declaration [--frontmatter TEXT | --file PATH | --batch]`.
//
// `--batch` reads newline-delimited JSON requests on stdin and writes one result per line,
// preserving order — the Python callers evaluate this once per page, and a process start per
// page would cost more than the interpreter start the port removes.
func runGoalsDeclaration(argv []string, in io.Reader, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("goals-declaration", flag.ContinueOnError)
	flags.SetOutput(errOut)
	frontmatter := flags.String("frontmatter", "", "the frontmatter block text to read")
	file := flags.String("file", "", "a page file; its leading frontmatter block is read")
	batch := flags.Bool("batch", false, "read newline-delimited JSON requests from stdin")
	_ = flags.Bool("json", false, "emit JSON (the only output mode; accepted for parity)")
	if err := flags.Parse(argv); err != nil {
		return 2
	}
	if *batch {
		return runGoalsDeclarationBatch(in, out, errOut)
	}
	if *file != "" {
		raw, err := os.ReadFile(*file)
		if err != nil {
			fmt.Fprintf(errOut, "goals-declaration: %v\n", err)
			return 1
		}
		*frontmatter = frontmatterBlock(string(raw))
	}
	names := goalsdeclaration.GoalNames(*frontmatter)
	if names == nil {
		names = []string{}
	}
	if err := json.NewEncoder(out).Encode(goalsDeclarationResult{Goals: names}); err != nil {
		fmt.Fprintf(errOut, "goals-declaration: %v\n", err)
		return 1
	}
	return 0
}

// frontmatterBlock returns the YAML block between the leading `---` delimiters, or the text
// unchanged when it carries no delimiters.
func frontmatterBlock(text string) string {
	if !strings.HasPrefix(text, "---") {
		return text
	}
	rest := strings.TrimPrefix(text, "---")
	if end := strings.Index(rest, "\n---"); end >= 0 {
		return strings.TrimPrefix(rest[:end], "\n")
	}
	return strings.TrimPrefix(rest, "\n")
}

// runGoalsDeclarationBatch answers every request on stdin, one JSON object per line.
func runGoalsDeclarationBatch(in io.Reader, out, errOut io.Writer) int {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	encoder := json.NewEncoder(out)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var request goalsDeclarationRequest
		if err := json.Unmarshal([]byte(line), &request); err != nil {
			fmt.Fprintf(errOut, "goals-declaration: %v\n", err)
			return 1
		}
		names := goalsdeclaration.GoalNames(request.Frontmatter)
		if names == nil {
			names = []string{}
		}
		if err := encoder.Encode(goalsDeclarationResult{Goals: names}); err != nil {
			fmt.Fprintf(errOut, "goals-declaration: %v\n", err)
			return 1
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintf(errOut, "goals-declaration: %v\n", err)
		return 1
	}
	return 0
}
