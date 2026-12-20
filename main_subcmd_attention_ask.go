// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpoll"
	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

// attentionAskPostExitRefused is the exit code for a `_ConfigRefused`-class refusal: 2,
// the shell's "misuse" convention, and what every script-level `REFUSED` case returns.
const attentionAskPostExitRefused = 2

// attentionAskMechanisms is the accepted `--mechanism` set. `permission` is deliberately
// absent: a permission gate is released only by an arm answer carrying `resolved_by`.
var attentionAskMechanisms = map[string]bool{"message": true, "ack": true}

// attentionAskProducerKinds and attentionAskRisks are the Python argparse `choices`
// for `--producer-kind` and `--risk`; an out-of-set value is a parser rejection (exit 2).
var (
	attentionAskProducerKinds = map[string]bool{
		"session": true, "manager": true, "agent": true, "cron": true, "dark-factory": true,
	}
	attentionAskRisks = map[string]bool{"": true, "routine": true, "decision": true, "risk": true}
)

func init() {
	registerSubcommand("attention-ask", runAttentionAsk)
}

// runAttentionAsk is the Go home of `scripts/attention-ask`. `post` runs through
// `pkg/attentionaskpost` and `poll` in-process through `pkg/attentionaskpoll`;
// `post-batch` and `decline` are later slices, so the unknown-verb branch is a
// placeholder for them.
func runAttentionAsk(argv []string) int {
	if len(argv) == 0 {
		fmt.Fprintln(os.Stderr, "attention-ask: a verb is required (post, poll)")
		return attentionAskPostExitRefused
	}
	switch argv[0] {
	case "post":
		return runAttentionAskPost(argv[1:])
	case "poll":
		return attentionaskpoll.Run(
			context.Background(), attentionaskpoll.ConfigFromEnv(), argv[1:], os.Stdout, os.Stderr)
	default:
		fmt.Fprintf(os.Stderr, "attention-ask: unknown verb %q\n", argv[0])
		return attentionAskPostExitRefused
	}
}

// attentionAskPostFlags is the `post` verb's flag surface — every flag the
// Python's `post` subparser accepts.
type attentionAskPostFlags struct {
	dedupKey        *string
	payload         *string
	context         *string
	vault           *string
	mechanism       *string
	options         *[]string
	recommend       *string
	force           *bool
	producerID      *string
	producerKind    *string
	livenessRef     *string
	subjectPage     *string
	interruptClass  *string
	risk            *string
	expiresAt       *string
	closer          *string
	subject         *string
	managerDeclined *string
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

// runAttentionAskPost parses the flag surface and hands the arguments to
// `attentionaskpost.CmdPost` (the Go home of the Python's `cmd_post`). The
// pre-checks mirror argparse's own rejections — a missing required flag or an
// invalid `--mechanism` choice — which exit 2 before any business logic runs.
func runAttentionAskPost(argv []string) int {
	flags, values := newAttentionAskPostFlagSet()
	if err := flags.Parse(argv); err != nil {
		// An argument-parser failure: exit 2, and the stream is Go's own. The captured
		// argparse cases are exit-code-only parity for exactly this reason.
		return attentionAskPostExitRefused
	}
	// argparse `required=True` checks flag PRESENCE, not emptiness: `--dedup-key ""`
	// is accepted by the Python, a missing flag is not. A stray positional is an
	// argparse "unrecognized arguments" error.
	seen := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { seen[f.Name] = true })
	if !seen["dedup-key"] || !seen["payload"] || flags.NArg() != 0 {
		return attentionAskPostExitRefused
	}
	if !attentionAskMechanisms[*values.mechanism] {
		return attentionAskPostExitRefused
	}
	if !attentionAskProducerKinds[*values.producerKind] || !attentionAskRisks[*values.risk] {
		return attentionAskPostExitRefused
	}
	return attentionaskpost.CmdPost(context.Background(), attentionaskpost.PostArgs{
		ProducerID:      *values.producerID,
		ProducerKind:    *values.producerKind,
		LivenessRef:     *values.livenessRef,
		DedupKey:        *values.dedupKey,
		InterruptClass:  *values.interruptClass,
		Risk:            *values.risk,
		Payload:         *values.payload,
		Context:         *values.context,
		Closer:          *values.closer,
		Option:          *values.options,
		Recommend:       *values.recommend,
		Subject:         *values.subject,
		SubjectPage:     *values.subjectPage,
		ExpiresAt:       *values.expiresAt,
		Mechanism:       *values.mechanism,
		Force:           *values.force,
		Vault:           *values.vault,
		ManagerDeclined: *values.managerDeclined,
		SessionID:       os.Getenv("CLAUDE_CODE_SESSION_ID"),
		DecisionClient:  newDecisionVaultClient(),
		Now:             time.Now().UTC(),
	}, os.Stdout)
}
