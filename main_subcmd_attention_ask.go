// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	stderrors "errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

// attentionAskPostExitRefused is the exit code for a `_ConfigRefused`-class refusal:
// 2, the shell's "misuse" convention, and the value every script-level `REFUSED` case
// in the captured fixtures returns.
const attentionAskPostExitRefused = 2

// attentionAskPostExitSubjectPage is the exit code for a `--subject-page` refusal: 1,
// NOT 2. The Python raises SystemExit there, and the captured fixtures record the
// difference — a port that returns 2 for every refusal diverges on that case.
const attentionAskPostExitSubjectPage = 1

// attentionAskMechanisms is the accepted `--mechanism` set. `permission` is deliberately
// absent: a permission gate is released only by an arm answer carrying `resolved_by`,
// which the board never sends, so a card minted here could not release one.
var attentionAskMechanisms = map[string]bool{"message": true, "ack": true}

func init() {
	registerSubcommand("attention-ask", runAttentionAsk)
}

// runAttentionAsk is the Go home of `scripts/attention-ask.py`. Slice 1 ports the
// `post` verb's input and validation stage; `post-batch` and `decline` are later
// slices, so the unknown-verb branch is a placeholder for them rather than final
// dispatch.
func runAttentionAsk(argv []string) int {
	if len(argv) == 0 {
		fmt.Fprintln(os.Stderr, "attention-ask: a verb is required (post)")
		return attentionAskPostExitRefused
	}
	switch argv[0] {
	case "post":
		return runAttentionAskPost(argv[1:])
	default:
		fmt.Fprintf(os.Stderr, "attention-ask: unknown verb %q\n", argv[0])
		return attentionAskPostExitRefused
	}
}

// attentionAskPostFlags is the `post` verb's flag surface.
//
// The WHOLE set is registered, not only the flags slice 1 reads: later slices then do
// not re-touch this block. Flags with no reader yet are accepted and ignored, and the
// struct field that will consume each is named in the comment beside it.
type attentionAskPostFlags struct {
	dedupKey        *string
	payload         *string
	context         *string // slice 3 (payload/transport)
	vault           *string // slice 2 (guard chain)
	mechanism       *string
	options         *[]string
	recommend       *string
	force           *bool   // slice 2 (guard chain)
	producerID      *string // slice 1: producer resolution reads it; refusal lands in slice 2
	producerKind    *string // slice 1 helper `producer_kind_for`, ported in slice 6
	livenessRef     *string // slice 3 (transport)
	subjectPage     *string
	interruptClass  *string // slice 4 (ledger/rendering)
	risk            *string // slice 4
	expiresAt       *string
	closer          *string // slice 2 (operator-only-by-form)
	subject         *string // slice 2 (reload-route)
	managerDeclined *string // slice 2 (manager-decline)
}

// newAttentionAskPostFlagSet declares every flag the Python's `post` subparser accepts.
func newAttentionAskPostFlagSet() (*flag.FlagSet, *attentionAskPostFlags) {
	flags := flag.NewFlagSet("attention-ask post", flag.ContinueOnError)
	// Go's flag package writes its own usage text on error; the Python's argparse text
	// cannot be reproduced (see the fixture README), so it is discarded and the caller
	// maps the exit code itself.
	flags.SetOutput(io.Discard)
	options := make([]string, 0)
	values := &attentionAskPostFlags{
		dedupKey:        flags.String("dedup-key", "", "the store's dedup key"),
		payload:         flags.String("payload", "", "the card body"),
		context:         flags.String("context", "", ""),
		vault:           flags.String("vault", "", ""),
		mechanism:       flags.String("mechanism", "message", "message or ack"),
		options:         &options,
		recommend:       flags.String("recommend", "", "the recommended option label"),
		force:           flags.Bool("force", false, ""),
		producerID:      flags.String("producer-id", "", ""),
		producerKind:    flags.String("producer-kind", "session", ""),
		livenessRef:     flags.String("liveness-ref", "", ""),
		subjectPage:     flags.String("subject-page", "", "kind:vault:name"),
		interruptClass:  flags.String("interrupt-class", "pick", ""),
		risk:            flags.String("risk", "", ""),
		expiresAt:       flags.String("expires-at", "", "RFC3339 deadline"),
		closer:          flags.String("closer", "", ""),
		subject:         flags.String("subject", "", ""),
		managerDeclined: flags.String("manager-declined", "", ""),
	}
	flags.Func("option", "an option label; repeatable", func(value string) error {
		options = append(options, value)
		return nil
	})
	return flags, values
}

// runAttentionAskPost parses and validates, then reports that the stages beyond input
// validation are not yet ported.
//
// Every refusal in slice 1 happens BEFORE transport, so this returns without touching
// the store — which is what makes the captured fixtures safe to replay.
func runAttentionAskPost(argv []string) int {
	flags, values := newAttentionAskPostFlagSet()
	if err := flags.Parse(argv); err != nil {
		// An argument-parser failure: exit 2, and the stream is Go's own. The captured
		// argparse cases are exit-code-only parity for exactly this reason.
		return attentionAskPostExitRefused
	}
	if *values.dedupKey == "" || *values.payload == "" {
		return attentionAskPostExitRefused
	}
	if !attentionAskMechanisms[*values.mechanism] {
		return attentionAskPostExitRefused
	}

	// Validation order matches the Python's: options, then expires-at, then
	// subject-page. With more than one invalid input the order decides WHICH refusal
	// is printed — and the two refusal classes differ in stream and exit code, so a
	// reordering flips the observable result.
	if _, err := attentionaskpost.BuildOptions(*values.options, *values.recommend); err != nil {
		return reportAttentionAskRefusal(err)
	}
	if _, err := attentionaskpost.ExpiresAtOrDefault(*values.expiresAt, time.Now().UTC()); err != nil {
		return reportAttentionAskRefusal(err)
	}
	if _, err := attentionaskpost.SubjectOf(*values.subjectPage); err != nil {
		return reportAttentionAskRefusal(err)
	}

	// Slice 1 ends here: the guard chain, transport, ledger and orchestration are later
	// slices. Saying so plainly beats a silent success that mints nothing.
	fmt.Fprintln(os.Stderr, "attention-ask: post is ported through input validation only "+
		"(slice 1 of 6); the posting stages are not implemented yet")
	return attentionAskPostExitRefused
}

// reportAttentionAskRefusal maps an error to its stream and exit code.
//
// ⚠️ The two classes differ in BOTH, and the split lives here because the Python's
// `_ConfigRefused` catcher (`_post_and_report`) is a later slice. Collapsing them would
// make a bad argument read to a caller as a dead store.
func reportAttentionAskRefusal(err error) int {
	var subjectPage attentionaskpost.SubjectPageError
	if stderrors.As(err, &subjectPage) {
		// The message already carries the `REFUSED: ` prefix.
		fmt.Fprintln(os.Stderr, subjectPage.Message)
		return attentionAskPostExitSubjectPage
	}
	var refused attentionaskpost.ConfigRefusedError
	if stderrors.As(err, &refused) {
		fmt.Fprintf(os.Stdout, "REFUSED: %s\n", refused.Message)
		return attentionAskPostExitRefused
	}
	fmt.Fprintf(os.Stdout, "REFUSED: %s\n", err.Error())
	return attentionAskPostExitRefused
}
