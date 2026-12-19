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

	"github.com/bborbe/claude-supervisor/pkg"
)

// `claude-wrapper flag-provenance` — `flag_provenance.py`'s public surface
// (`scalar`, `flag_set`, `flag_admits`, `flag_refusal`, `is_approved`,
// `approval_instant`) behind one verb, so `open-queue.py`, `flagged-rows.py`,
// `inbox.py`, `keeper-census.py` and the rest reach the Go predicate without
// loading the script by path.
//
// The whole surface is reported at once rather than one function per invocation:
// every caller asks several of these questions about the same page, and a verb
// per question would cost a process start each.
func init() {
	registerSubcommand("flag-provenance", func(argv []string) int {
		return runFlagProvenance(argv, os.Stdout, os.Stderr)
	})
}

// flagProvenanceResult is the JSON shape a caller parses. `refusal` is omitted
// when the flag admits the row; `approval_instant` is omitted when it is not
// approved — the Python's `None` in both cases.
// `refusal` and `approval_instant` are pointers WITHOUT `omitempty`: the Python
// returns `None` for absent and `""` for present-but-empty, and a legacy flag's
// approval instant IS the empty string. Collapsing those two into one JSON null
// reads a legacy approval as no approval at all.
type flagProvenanceResult struct {
	FlagSet         bool    `json:"flag_set"`
	Admits          bool    `json:"admits"`
	Approved        bool    `json:"approved"`
	Refusal         *string `json:"refusal"`
	ApprovalInstant *string `json:"approval_instant"`
}

// runFlagProvenance dispatches one invocation:
// `flag-provenance --file <path> [--kind task|goal|topic] [--json]`.
func runFlagProvenance(argv []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("flag-provenance", flag.ContinueOnError)
	fs.SetOutput(errOut)
	file := fs.String("file", "", "page whose frontmatter block is read")
	kind := fs.String("kind", "task", "row kind: task, goal or topic")
	asJSON := fs.Bool("json", false, "emit one JSON object instead of plain text")
	batch := fs.Bool("batch", false, "read newline-delimited JSON requests from stdin")
	constants := fs.Bool("constants", false, "emit the rule's own sets instead of a verdict")

	if err := fs.Parse(argv); err != nil {
		return 2
	}
	if *batch {
		return runFlagProvenanceBatch(os.Stdin, out, errOut)
	}
	if *constants {
		return emitFlagProvenanceConstants(out, errOut)
	}
	if *file == "" {
		fmt.Fprintln(errOut,
			"usage: claude-wrapper flag-provenance --file <path> [--kind task|goal|topic] [--json]")
		return 2
	}

	row, found, rowErr := flagProvenanceRow(*kind, *file)
	if rowErr != nil {
		fmt.Fprintf(errOut, "flag-provenance: %v\n", rowErr)
		return 1
	}
	var result flagProvenanceResult
	if !found {
		// The page did not resolve to a vault-api row — the same answer an
		// unreadable file gave: every predicate false and the refusal names it.
		refusal := "unreadable page"
		result = flagProvenanceResult{Refusal: &refusal}
	} else {
		result = flagProvenanceResult{
			FlagSet:         pkg.FlagSetRow(row),
			Admits:          pkg.FlagAdmitsRow(row),
			Approved:        pkg.IsApprovedRow(row),
			Refusal:         pkg.FlagRefusalRow(row),
			ApprovalInstant: pkg.ApprovalInstantRow(row),
		}
	}

	if *asJSON {
		if err := json.NewEncoder(out).Encode(result); err != nil {
			fmt.Fprintf(errOut, "flag-provenance: %v\n", err)
			return 1
		}
		return 0
	}

	fmt.Fprintf(out, "flag_set=%t admits=%t approved=%t\n",
		result.FlagSet, result.Admits, result.Approved)
	return 0
}

// flagProvenanceConstants is the rule's own sets, for a caller that needs the
// vocabulary rather than a verdict — `flagged-rows.py` and `topic-keepalive.py` read
// `FLAG_TRUTHY` and `OPENING_ACTORS` to build their own error text.
type flagProvenanceConstants struct {
	OpeningActors []string `json:"opening_actors"`
	FlagTruthy    []string `json:"flag_truthy"`
}

// emitFlagProvenanceConstants writes the sets as one JSON object.
func emitFlagProvenanceConstants(out, errOut io.Writer) int {
	payload := flagProvenanceConstants{
		OpeningActors: pkg.OpeningActors,
		FlagTruthy:    pkg.FlagTruthyValues(),
	}
	if err := json.NewEncoder(out).Encode(payload); err != nil {
		fmt.Fprintf(errOut, "flag-provenance: %v\n", err)
		return 1
	}
	return 0
}

// flagProvenanceRequest is one line of a `--batch` stream: a frontmatter block
// already read by the caller, and the row kind it is being judged as.
type flagProvenanceRequest struct {
	Block string `json:"block"`
	Kind  string `json:"kind"`
}

// runFlagProvenanceBatch evaluates every request on stdin and writes one result
// per line, preserving order.
//
// It exists because the Python callers evaluate this predicate once per row. A
// process start per row would cost more than the interpreter start the port
// removes, which is the opposite of what the switchover is for.
func runFlagProvenanceBatch(in io.Reader, out, errOut io.Writer) int {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	encoder := json.NewEncoder(out)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var request flagProvenanceRequest
		if err := json.Unmarshal([]byte(line), &request); err != nil {
			fmt.Fprintf(errOut, "flag-provenance: %v\n", err)
			return 1
		}
		kind := request.Kind
		if kind == "" {
			kind = "task"
		}
		block := request.Block
		result := flagProvenanceResult{
			FlagSet:         pkg.FlagSet(block, kind),
			Admits:          pkg.FlagAdmits(block, kind),
			Approved:        pkg.IsApproved(&block, kind),
			Refusal:         pkg.FlagRefusal(&block, kind),
			ApprovalInstant: pkg.ApprovalInstant(&block, kind),
		}
		if err := encoder.Encode(result); err != nil {
			fmt.Fprintf(errOut, "flag-provenance: %v\n", err)
			return 1
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintf(errOut, "flag-provenance: %v\n", err)
		return 1
	}
	return 0
}

// flagProvenanceRow resolves the page's typed vault-api row from its filesystem
// path. found=false is the `unreadable page` answer; an error is an index outage
// and fails closed (exit 1), never an empty verdict.
func flagProvenanceRow(kind, path string) (pkg.VaultAPIRow, bool, error) {
	client := pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL)
	lister := pkg.NewVaultAPILister(client)
	return pkg.VaultRowByFile(context.Background(), client, lister, kind, path)
}
