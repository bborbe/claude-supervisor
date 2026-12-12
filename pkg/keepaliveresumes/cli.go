// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package keepaliveresumes is the `claude-wrapper keepalive-resumes` helper.
//
// It answers one question for a Python consumer: where a subject's resume stamps
// are recorded, and what they say. The path and the file's shape are
// `pkg.TopicKeepaliveStore`'s, so this helper is a thin CLI over that store rather
// than a second definition — `manager-receipt.py` reads a resume's proof through
// it instead of importing the Python script the store replaced.
package keepaliveresumes

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
)

// Exit codes. A missing ledger is a normal answer (empty document), not an error.
const (
	// ExitOK is a printed document, empty or not.
	ExitOK = 0
	// ExitFailure is a document that could not be encoded.
	ExitFailure = 1
	// ExitUsage is a bad invocation.
	ExitUsage = 2
)

// branches are the tiers a ledger is keyed by.
var branches = []string{"goal", "topic"}

// RunCLI is the `claude-wrapper keepalive-resumes` entry point.
//
// It prints the ledger as one JSON line: `{"resumes": [...], "sessions": [[t, sid]]}`.
// The shape is the file's own, so a caller parses the same document it would have
// read from disk.
func RunCLI(stdout, stderr io.Writer, args []string) int {
	fs := flag.NewFlagSet("keepalive-resumes", flag.ContinueOnError)
	fs.SetOutput(stderr)
	vault := fs.String("vault", "", "the vault ROOT path")
	subject := fs.String("subject", "", "the goal or topic page title, verbatim")
	branch := fs.String("branch", "goal", "goal | topic")
	if err := fs.Parse(args); err != nil {
		return ExitUsage
	}
	// Go's flag stops at the first non-flag word, so an unquoted
	// `--subject My Goal` would silently take `My` and drop the rest.
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "keepalive-resumes: unrecognized arguments: %s\n", strings.Join(fs.Args(), " "))
		return ExitUsage
	}
	if *vault == "" {
		fmt.Fprintln(stderr, "keepalive-resumes: --vault is required")
		return ExitUsage
	}
	if *subject == "" {
		fmt.Fprintln(stderr, "keepalive-resumes: --subject is required")
		return ExitUsage
	}
	if !validBranch(*branch) {
		fmt.Fprintf(stderr, "keepalive-resumes: --branch must be one of %s\n", strings.Join(branches, ", "))
		return ExitUsage
	}

	document := pkg.NewTopicKeepaliveStore(*vault, *subject, *branch).ResumeDocument()
	encoded, err := json.Marshal(document)
	if err != nil {
		fmt.Fprintf(stderr, "keepalive-resumes: encode ledger failed: %v\n", err)
		return ExitFailure
	}
	fmt.Fprintln(stdout, string(encoded))
	return ExitOK
}

// validBranch reports whether branch is one of the ledger's tiers.
func validBranch(branch string) bool {
	for _, known := range branches {
		if branch == known {
			return true
		}
	}
	return false
}
