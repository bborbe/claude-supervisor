// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package rebaseagent

import (
	"encoding/json"
	"flag"
	"io"
	"os"
	"path/filepath"
	"time"
)

// Exit codes the caller reads.
const (
	ExitClean         = 0
	ExitSomethingLeft = 1
	ExitError         = 2
)

// ReposFileDefault is the repo set's default path.
const ReposFileDefault = "/etc/rebase-agent/repos"

// MainDeps are the entry point's seams.
type MainDeps struct {
	Stdout io.Writer
	Stderr io.Writer
	Env    Env
	Now    func() time.Time
	// ReadFile reads the repo set.
	ReadFile func(path string) (string, error)
	// Process is one PR's verdict.
	Process func(cfg Repo, pr PR) Row
	// ListPRs is the open PRs for one repo.
	ListPRs func(cfg Repo) ([]PR, error)
	// FetchMaster refreshes origin/master for one repo.
	FetchMaster func(cfg Repo) error
	// Home is the operator's home, for the derived clone path.
	Home string
	// StateDir is where the run records land.
	StateDir string
}

// WriteState writes the per-run state and returns its path and payload.
//
// `trigger` is part of the payload rather than only of the printed line: the state file is what
// a later run reads to tell a scheduled sweep from a hand-started one.
func WriteState(
	directory string,
	rows []Row,
	errors []string,
	trigger string,
	now time.Time,
) (string, map[string]any, error) {
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return "", nil, err
	}
	payload := map[string]any{
		"generated_at": now.UTC().Format("2006-01-02T15:04:05-07:00"),
		"trigger":      trigger,
		"errors":       errors,
		"rows":         rows,
	}
	encoded, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", nil, err
	}
	for _, name := range []string{now.UTC().Format(StateStamp) + ".json", "latest.json"} {
		if err := os.WriteFile(filepath.Join(directory, name), encoded, 0o644); err != nil {
			return "", nil, err
		}
	}
	if err := PruneState(directory, StateKeep); err != nil {
		return "", nil, err
	}
	return StatePath(directory, now), payload, nil
}

// Main runs one sweep and returns the process exit code.
//
// ⚠️ **A repo named on the command line that is not in the set is an error, not a no-op.** It
// used to filter the rows to empty and print the clean-queue line, reading as "nothing is behind"
// when the truth is "this repo was never examined" — measured 2026-11-13 on two PRs that were
// both CONFLICTING and both reported clean.
func Main(argv []string, deps MainDeps) int {
	fs := flag.NewFlagSet("rebase-agent", flag.ContinueOnError)
	fs.SetOutput(deps.Stderr)
	var only []string
	fs.Func("repo", "restrict to one owner/repo (repeatable)", func(v string) error {
		only = append(only, v)
		return nil
	})
	prNumber := fs.Int("only", 0, "process one PR number")
	jsonOut := fs.Bool("json", false, "machine-readable output")
	stateDir := fs.String("state-dir", "", "where the run records land")
	reposFile := fs.String("repos-file", ReposFileDefault, "the repo set")
	trigger := fs.String("trigger", "manual", "what started this run")
	if err := fs.Parse(argv); err != nil {
		return ExitError
	}

	text, err := deps.ReadFile(*reposFile)
	if err != nil {
		_, _ = io.WriteString(deps.Stderr, "repo set: could not be read from "+*reposFile+": "+err.Error()+"\n")
		return ExitError
	}
	repos, err := ParseRepoSet(text, *reposFile, deps.Home)
	if err != nil {
		_, _ = io.WriteString(deps.Stderr, "repo set: "+err.Error()+"\n")
		return ExitError
	}

	known := make(map[string]struct{}, len(repos))
	for _, cfg := range repos {
		known[cfg.Repo] = struct{}{}
	}
	var cfgs []Repo
	for _, cfg := range repos {
		if len(only) == 0 || contains(only, cfg.Repo) {
			cfgs = append(cfgs, cfg)
		}
	}
	var unknown []string
	for _, name := range only {
		if _, ok := known[name]; !ok {
			unknown = append(unknown, name)
		}
	}

	var rows []Row
	var errors []string
	for _, cfg := range cfgs {
		prs, err := deps.ListPRs(cfg)
		if err == nil {
			err = deps.FetchMaster(cfg)
		}
		if err != nil {
			errors = append(errors, cfg.Repo+": "+err.Error())
			rows = append(rows, Row{
				Repo: cfg.Repo, PR: "-", Branch: "-", Verdict: VerdictUnknown,
				Reason: "queue could not be read: " + err.Error(),
			})
			continue
		}
		for _, pr := range prs {
			if *prNumber != 0 && pr.Number != *prNumber {
				continue
			}
			if !NeedsRebase(PullRequest{
				MergeStateStatus: pr.MergeState, Mergeable: pr.Mergeable,
			}) {
				continue
			}
			rows = append(rows, deps.Process(cfg, pr))
		}
	}

	dir := deps.StateDir
	if *stateDir != "" {
		dir = *stateDir
	}
	path, payload, err := WriteState(dir, rows, errors, *trigger, deps.Now())
	if err != nil {
		_, _ = io.WriteString(deps.Stderr, "state: "+err.Error()+"\n")
		return ExitError
	}

	if *jsonOut {
		encoded, _ := json.MarshalIndent(map[string]any{
			"state": path, "trigger": *trigger, "errors": errors,
			"repos_examined": repoNames(cfgs), "repos_not_in_set": unknown, "rows": rows,
		}, "", "  ")
		_, _ = deps.Stdout.Write(encoded)
		_, _ = io.WriteString(deps.Stdout, "\n")
	} else {
		_, _ = io.WriteString(deps.Stdout, RecordLine(payload, path)+"\n")
		if len(unknown) > 0 {
			_, _ = io.WriteString(deps.Stdout,
				"repo not in the rebase set: "+join(unknown)+" — not examined, not clean\n")
		}
		if len(cfgs) > 0 {
			_, _ = io.WriteString(deps.Stdout, Render(rows)+"\n")
		}
		_, _ = io.WriteString(deps.Stdout, "\nstate: "+path+"\n")
	}

	if len(errors) > 0 {
		return ExitError
	}
	if len(unknown) > 0 && len(cfgs) == 0 {
		return ExitError
	}
	for _, row := range rows {
		if row.Verdict != VerdictPush {
			return ExitSomethingLeft
		}
	}
	return ExitClean
}

// contains reports whether list holds value.
func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// repoNames is the examined set.
func repoNames(cfgs []Repo) []string {
	out := make([]string, 0, len(cfgs))
	for _, cfg := range cfgs {
		out = append(out, cfg.Repo)
	}
	return out
}

// join renders a list for one line.
func join(list []string) string {
	out := ""
	for i, item := range list {
		if i > 0 {
			out += ", "
		}
		out += item
	}
	return out
}
