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
	"path/filepath"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/goalsdeclaration"
	"github.com/bborbe/claude-supervisor/pkg/roundreadings"
)

// `claude-wrapper round-readings` — compute the round's readings and write one file,
// or verify an existing one. Registered through the shared dispatcher in
// `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("round-readings", func(argv []string) int {
		return runRoundReadings(argv, os.Stdout, os.Stderr)
	})
}

// runRoundReadings is `round-readings --subject S [--tracked F] [--verify[=PATH]]
// [--vault V] [--interval N] [--out F] [--endpoint URL] [--registry-dir D]`.
func runRoundReadings(argv []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("round-readings", flag.ContinueOnError)
	flags.SetOutput(errOut)
	tracked := flags.String("tracked", "", "the caller's tracked set, one name per line")
	subject := flags.String("subject", "", "the reading's subject (required)")
	verifyPath := flags.String("verify", "",
		"check an existing readings file and print the refusal; PATH defaults to --out")
	vault := flags.String("vault", "", "vault root, for resolving a name to its task file")
	interval := flags.Int("interval", 900,
		"the clamped tick interval in seconds (the frozen threshold is 1x)")
	outPath := flags.String("out", "", "override the output path")
	endpoint := flags.String("endpoint", "", "attention-store base URL override")
	registryDir := flags.String("registry-dir", "", "override the identity registry path")

	if err := flags.Parse(normaliseBareVerify(argv)); err != nil {
		return 2
	}

	clamped := roundreadings.ClampInterval(*interval)
	now := float64(time.Now().Unix())
	verifyGiven := false
	flags.Visit(func(visited *flag.Flag) {
		if visited.Name == "verify" {
			verifyGiven = true
		}
	})

	if verifyGiven {
		target := *verifyPath
		if target == "" {
			target = *outPath
		}
		if target == "" {
			target = roundreadings.ReadingsPath(*subject)
		}
		code, message := roundreadings.Verify(*subject, target, float64(clamped), now)
		fmt.Fprintln(out, message)
		return code
	}

	if *tracked == "" {
		fmt.Fprintln(errOut, "round-readings: --tracked is required unless --verify is given")
		return 2
	}

	members := roundreadings.ReadTracked(*tracked)
	// ⚠️ `goalNames` is the fourth seam, and it is the one whose nil is NOT neutral.
	// `ResolveTrackedByMember` admits a task only through its `goals:` declaration, so a
	// nil reader leaves every task's Goals empty and no goal member can ever admit a row:
	// measured 2026-12-11 on 0.446.1, a topic round over six declared goals resolved
	// `unresolved` with `matched_members: 0` and every tracked row unseen. The Python this
	// replaced read the declaration internally; the port turned that into an injected seam
	// and left this call site nil. `goalsdeclaration.GoalNames` is the ONE normaliser for
	// every `goals:` shape, so the admission rule stays single-homed.
	resolved, matched := roundreadings.ResolveTrackedByMember(
		*vault, members, goalsdeclaration.GoalNames)
	trackedRows := make([]roundreadings.TrackedRow, 0, len(resolved))
	for _, task := range resolved {
		mtime := task.MTime
		trackedRows = append(trackedRows, roundreadings.TrackedRow{
			Name:     task.Name,
			Sessions: task.Sessions,
			MTime:    &mtime,
		})
	}

	// ⚠️ The three seams are wired here, at the composition root, because each joins a
	// sibling that still has its own owner. Leaving them nil is not neutral: `Compute`
	// fills a nil liveness with UNKNOWN and a nil transcript age with `+Inf` for every
	// row, and the sweep reader is told this document WINS over its own inputs — so a
	// nil seam turns every tracked row UNVERIFIED. That is a regression from the Python,
	// which wired all three.
	//
	// Liveness execs `session-liveness.py --check`, the same instrument the Python
	// loaded, for the same reason `pkg`'s own probe does: re-deriving it in Go would
	// put two definitions of one judgement in the fleet.
	projectsDir := os.Getenv("PROJECTS_DIR")
	if projectsDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			projectsDir = filepath.Join(home, ".claude", "projects")
		}
	}
	livenessProbe := pkg.NewSessionLivenessProbe(pkg.SessionLivenessScript)
	livenessSeam := func(sessionIDs []string) string {
		if len(sessionIDs) == 0 {
			return roundreadings.LivenessUnknown
		}
		live, absent := false, true
		for _, sessionID := range sessionIDs {
			verdict, _ := livenessProbe(context.Background(), sessionID)
			switch verdict {
			case pkg.SessionVerdictLive:
				live, absent = true, false
			case pkg.SessionVerdictAbsent:
				// ABSENT only holds if every id is ABSENT.
			default:
				absent = false
			}
		}
		if live {
			return roundreadings.LivenessLive
		}
		if absent {
			return roundreadings.LivenessAbsent
		}
		return roundreadings.LivenessUnknown
	}

	// The dispatcher hands a subcommand argv, not a context, so this boundary is where
	// the context is created — the library below threads it through rather than
	// synthesising its own.
	doc := roundreadings.Compute(context.Background(), roundreadings.ComputeInput{
		ProjectsDir:    projectsDir,
		Liveness:       livenessSeam,
		TranscriptAge:  roundreadings.TranscriptAgeFunc(projectsDir, now),
		Subject:        *subject,
		Members:        members,
		Tracked:        trackedRows,
		MatchedMembers: matched,
		Feed: roundreadings.FeedPanes(func() (map[string]interface{}, string) {
			return roundreadings.ReadFeedPayload(
				context.Background(), *endpoint, roundreadings.FeedPayloadTimeout, nil)
		}),
		Endpoint:       *endpoint,
		VaultRoot:      *vault,
		Interval:       float64(clamped),
		Now:            now,
		RoundStartedAt: roundStartedAtOrZero(*subject),
		// ⚠️ The MCP server's version probe is NOT wired yet: it lives in
		// `mcp-version-gap.py`, which has its own port owner. The document carries
		// `unread` with the reason rather than a silently absent field, which is what
		// Compute produces for a nil probe — the visible gap a reader needs until the
		// probe lands.
	})
	// ⚠️ `--registry-dir` is ACCEPTED AND NOT YET HONOURED: reading the identity
	// registry is `who-needs-me.registry_records`, a sibling script with its own port
	// owner. Until it lands, `ComputeInput.Registry` stays nil, which makes the
	// unrecorded-session scan inert — `resolution.unrecorded` reads `[]` rather than a
	// silent zero, and the gap is visible in the document.
	_ = registryDir

	written, err := roundreadings.Write(outPathOrSubject(*outPath, *subject), doc)
	if err != nil {
		fmt.Fprintln(errOut, "round-readings: "+err.Error())
		return 1
	}
	fmt.Fprintln(out, written)
	return 0
}

// outPathOrSubject resolves the output path: the override, else the subject's own.
func outPathOrSubject(override, subject string) string {
	if override != "" {
		return override
	}
	return roundreadings.ReadingsPath(subject)
}

// roundStartedAtOrZero returns the receipt's round start, or 0 when there is none.
func roundStartedAtOrZero(subject string) float64 {
	if started, ok := roundreadings.RoundStartedAt(subject); ok {
		return started
	}
	return 0
}

// normaliseBareVerify rewrites a bare `--verify` into `--verify=`.
//
// The Python declared `--verify` with `nargs="?"` and `const=""`, so a caller may pass
// it with no value at all. Go's flag package cannot express an optional string value —
// `--verify` alone is "flag needs an argument" — so the argv is normalised before
// parsing rather than changing the CLI contract the repointed callers already use.
func normaliseBareVerify(argv []string) []string {
	normalised := make([]string, 0, len(argv))
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		if arg != "--verify" && arg != "-verify" {
			normalised = append(normalised, arg)
			continue
		}
		next := index + 1
		if next >= len(argv) || (len(argv[next]) > 0 && argv[next][0] == '-') {
			normalised = append(normalised, arg+"=")
			continue
		}
		normalised = append(normalised, arg)
	}
	return normalised
}
