// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package check is the Go replacement for the repository's `check-*.py` lint
// gates. Each check keeps the Python script's name (its basename without the
// `check-` prefix), arguments, stdout and exit code, so `make precommit` calls
// Go instead of a Python interpreter. `claude-wrapper check <name>` and the
// standalone `cmd/check` binary both dispatch through Run.
package check

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
)

// Func is one lint check. root is the repository root; args are the check's own
// arguments after its name; stdout and stderr are where it writes; the returned
// int is the process exit code (0 pass, 1 fail, 2 refused — the same three-state
// discipline the Python scripts use).
type Func func(root string, args []string, stdout, stderr io.Writer) int

// registry maps a check name to its Go implementation. The name is the Python
// script's basename without the `check-` prefix and the `.py` suffix.
var registry = map[string]Func{
	"acting-legs":              runActingLegs,
	"bucket-clause":            runBucketClause,
	"budget":                   runBudget,
	"changelog":                runChangelog,
	"changelog-archive":        runChangelogArchive,
	"checkbox-regex-drift":     runCheckboxRegexDrift,
	"content-key-formula":      runContentKeyFormula,
	"drive-audit-budget":       runDriveAuditBudget,
	"drive-ledger-writes":      runDriveLedgerWrites,
	"drive-nudges-sent":        runDriveNudgesSent,
	"drive-unverifiable-paste": runDriveUnverifiablePaste,
	"fleet-screen":             runFleetScreen,
	"fleet-sweep-budget":       runFleetSweepBudget,
	"freeable-tabs-acted":      runFreeableTabsActed,
	"gate-class-order":         runGateClassOrder,
	"goal-closure-no-abort":    runGoalClosureNoAbort,
	"goal-row-clause":          runGoalRowClause,
	"handback-keys":            runHandbackKeys,
	"handback-reads":           runHandbackReads,
	"handback-size":            runHandbackSize,
	"headless-reap-close":      runHeadlessReapClose,
	"inflight-limb":            runInflightLimb,
	"manager-allowlist":        runManagerAllowlist,
	"manager-proposal-row":     runManagerProposalRow,
	"necessity-templates":      runNecessityTemplates,
	"open-hand-run":            runOpenHandRun,
	"own-parks-routing":        runOwnParksRouting,
	"provenance-sentence":      runProvenanceSentence,
	"py-count":                 runPyCount,
	"recording-step":           runRecordingStep,
	"spawn-keys":               runSpawnKeys,
	"spawn-mode":               runSpawnMode,
	"spawn-target":             runSpawnTarget,
	"round-gate-exit-code":     runRoundGateExitCode,
	"round-overlap":            runRoundOverlap,
	"round-split":              runRoundSplit,
	"save-output":              runSaveOutput,
	"step-when":                runStepWhen,
	"subject-write-scope":      runSubjectWriteScope,
	"takeover-tier":            runTakeoverTier,
	"topic-act-predicate-gate": runTopicActPredicateGate,
	"topic-goal-row-legend":    runTopicGoalRowLegend,
	"topic-loop-no-wakeup":     runTopicLoopNoWakeup,
	"topic-sweep-budget":       runTopicSweepBudget,
	"versions":                 runVersions,
	"worker-target":            runWorkerTarget,
	"wrote-nothing":            runWroteNothing,
}

// Run dispatches one check by name and returns its exit code. An unknown or
// absent name is a usage error (exit 2), never a silent pass.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: claude-wrapper check <name> [args...]")
		fmt.Fprintf(stderr, "known checks: %v\n", names())
		return 2
	}
	fn, ok := registry[args[0]]
	if !ok {
		fmt.Fprintf(stderr, "unknown check %q\n", args[0])
		return 2
	}
	root, err := RepoRoot()
	if err != nil {
		if !rootlessInvocation(args) {
			fmt.Fprintf(stderr, "check %s: %v\n", args[0], err)
			return 2
		}
		// A rootless tool mode reads no repository tree, so it must run where the caller
		// stands -- the drive leg invokes it from a vault cwd, which has no go.mod above it.
		root = ""
	}
	return fn(root, args[1:], stdout, stderr)
}

// rootlessInvocation reports whether this invocation reads no repository tree. The
// drive-audit-budget and topic-sweep-budget tool modes are invoked from a vault cwd, where
// no go.mod exists above; the Python tools they replace read nothing from the working
// directory, so requiring a repository root here would refuse every real call.
func rootlessInvocation(args []string) bool {
	if len(args) < 2 {
		return false
	}
	switch args[0] {
	case "drive-audit-budget":
		return containsArg(args[1:], driveAuditBudgetValueFlag)
	case "topic-sweep-budget":
		return containsArg(args[1:], topicSweepBudgetValueFlag)
	}
	return false
}

// containsArg reports whether target appears among args.
func containsArg(args []string, target string) bool {
	for _, arg := range args {
		if arg == target {
			return true
		}
	}
	return false
}

// names returns the registered check names, sorted for a stable usage line.
func names() []string {
	out := make([]string, 0, len(registry))
	for name := range registry {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// RepoRoot resolves the repository root by walking up from the working directory
// until a go.mod is found. It reproduces the Python scripts' repo root, which
// they derived as `Path(__file__).resolve().parent.parent` — the directory above
// scripts/. Invoked from the repo root (as `make` and CI do) the first candidate
// already matches.
func RepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no go.mod found from the working directory upward")
		}
		dir = parent
	}
}
