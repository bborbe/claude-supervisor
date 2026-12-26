// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"time"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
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

// roundReadingsVaultLister builds the lister pair the round-readings reader resolves
// its vault through. It is a package variable so a spec can supply a fixed vault list
// without a running vault-api; production leaves it nil and the real client is built.
var roundReadingsVaultLister func(root string) (pkg.VaultScopedTaskLister, pkg.VaultLister)

// roundReadingsLister returns the seam's listers for root, or the real vault-api pair.
func roundReadingsLister(root string) (pkg.VaultScopedTaskLister, pkg.VaultLister) {
	if roundReadingsVaultLister != nil {
		return roundReadingsVaultLister(root)
	}
	client := pkg.VaultAPIClientFromEnv(pkg.DefaultVaultAPIURL)
	return client, pkg.NewCachingVaultLister(pkg.NewVaultAPILister(client), pkg.VaultListCacheTTL)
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
	requireReceipt := flags.Bool("require-receipt", false,
		"refuse unless the round's receipt window is open (the manager round's readings leg)")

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

	// ⚠️ **The round's head is not optional, and this is the guard that makes it so.**
	// `manager-receipt --start` is the ONLY place the round's window opens
	// (`commands/steps/round-readings.md` step 1), and this leg is the first thing a
	// round runs. Measured 2026-12-11 (topic manager 29eee251, plugin 0.445.1): the round
	// read router rows 0a and 1, reconstructed row 2 as "dispatch the readings reader",
	// and never opened the step file at all — so `--start` never ran, this leg wrote a
	// document carrying `round_started_at: 0`, and every later `--record` answered
	// "no round in progress". The tail reported `skipped: receipt` only after every leg
	// had already run.
	//
	// A guard written into the step file cannot catch that: the manager never read it.
	// The one artifact the round DOES call is this binary, so the refusal lives here and
	// fires at the head of the round instead of at its tail.
	//
	// ⚠️ **It is opt-in, and that is not timidity.** `/supervisor:task-status` runs this
	// same command outside any round (`commands/task-status.md` step 3, with `--out`), so
	// a blanket refusal would refuse a snapshot for lacking a window it never claimed.
	// The manager round's readings leg passes the flag; every other caller does not.
	//
	// ⚠️ **Refuse, never repair.** The readings agent is forbidden to call `--start` (a
	// second call would clear fields the round had already recorded), so the only correct
	// recovery is the caller running the head. Synthesising a window here would describe a
	// round that already ran — the exact false green the receipt exists to close.
	if *requireReceipt {
		if _, open := roundreadings.RoundHeadOpen(*subject); !open {
			fmt.Fprintf(errOut, "REFUSED: no receipt window open for %q — the receipt "+
				"carries no open round head (`round_started_at` is missing or not "+
				"positive; open it with `manager-receipt --start --topic %q`), so this "+
				"leg's output could not be recorded against any round. Run the head, then "+
				"re-dispatch this leg.\n", *subject, *subject)
			return roundreadings.ExitRefused
		}
	}

	members := roundreadings.ReadTracked(*tracked)
	// The rows and their bodies come through vault-api now. `Goals` arrives on the
	// row, so the old `goalNames` seam — the normaliser the frontmatter parse fed —
	// is gone with that parse.
	client, vaultLister := roundReadingsLister(*vault)
	reader, readerErr := newRoundReadingsReader(
		context.Background(), client, vaultLister, *vault)
	if readerErr != nil {
		fmt.Fprintf(errOut, "round-readings: %v\n", readerErr)
		return 2
	}
	resolved, matched := roundreadings.ResolveTrackedByMember(
		context.Background(), reader, members)
	trackedRows := make([]roundreadings.TrackedRow, 0, len(resolved))
	for _, task := range resolved {
		mtime := task.MTime
		trackedRows = append(trackedRows, roundreadings.TrackedRow{
			Name:     task.Name,
			Status:   task.Status,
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
	// Liveness answers from the in-process oracle — the same registry, heartbeat
	// store, process table and transcript tree the `/liveness/oracle` route reads —
	// so one definition of the judgement serves both, with no Python at runtime.
	projectsDir := os.Getenv("PROJECTS_DIR")
	if projectsDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			projectsDir = filepath.Join(home, ".claude", "projects")
		}
	}
	oracleSources := pkg.DefaultOracleProbeSources(*endpoint, libtime.NewCurrentDateTime())
	oracleSources = pkg.CachedOracleProbeSources(oracleSources)
	livenessProbe := pkg.NewInProcessSessionLivenessProbe(oracleSources)
	// A finished task (`completed` / `aborted`) is never resumed, so its row skips
	// the per-id heartbeat confirmation GET on a list miss — the batched list read
	// still answers LIVE / ABSENT for it. Every open row keeps livenessProbe, so
	// a skipped lookup can never produce ABSENT for a row that is not finished.
	finishedLivenessProbe := pkg.NewInProcessFinishedSessionLivenessProbe(oracleSources)
	// One snapshot of the transcript tree serves every session id: TranscriptAgeFunc
	// globs projectsDir/*/<sid>.jsonl per id, measured 2026-12-21 at ~20 ms CPU per
	// glob (a 166-id invocation paid ~3.3 s). The oracle's own transcript source is
	// reused when it reads the same projectsDir; otherwise the age seam keeps its
	// projectsDir source rather than changing which tree the oracle reads.
	transcriptAgeSource := oracleSources.Transcript
	if projectsDir != pkg.DefaultProjectsDir() {
		transcriptAgeSource = pkg.CachedTranscriptSource(
			pkg.NewTranscriptSource(projectsDir, libtime.NewCurrentDateTime()),
		)
	}
	transcriptAge := func(sessionID string) float64 {
		idle := transcriptAgeSource.Snapshot(context.Background()).Idle(sessionID)
		if idle == nil {
			return math.Inf(1)
		}
		return idle.Seconds()
	}
	livenessSeam := func(sessionIDs []string, status string) string {
		if len(sessionIDs) == 0 {
			return roundreadings.LivenessUnknown
		}
		probe := livenessProbe
		if roundreadings.IsFinishedStatus(status) {
			probe = finishedLivenessProbe
		}
		live, absent := false, true
		for _, sessionID := range sessionIDs {
			verdict, _ := probe(context.Background(), sessionID)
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
		TranscriptAge:  transcriptAge,
		PaneCachePath:  roundreadings.DefaultPaneCachePath(),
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
		// the version-gap member, which has its own port owner. The document carries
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
