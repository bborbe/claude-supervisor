// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package rebaseagent

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// DefaultTimeout bounds one subprocess call.
const DefaultTimeout = 300 * time.Second

// Result is one command's outcome.
type Result struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// Runner runs one command in a directory. It is injected so the git layer is testable without
// a repository.
type Runner func(cmd []string, cwd string) (Result, error)

// Run is one command, refusing a timeout or a failed `check` with a reason that names the
// command — the reason ends up in the round's output, so it has to be legible on its own.
func Run(run Runner, cmd []string, cwd string, check bool) (Result, error) {
	result, err := run(cmd, cwd)
	if err != nil {
		return Result{}, ErrRefusal(strings.Join(cmd, " ") + " timed out after " +
			strconv.Itoa(int(DefaultTimeout/time.Second)) + "s")
	}
	if check && result.ExitCode != 0 {
		return Result{}, ErrRefusal(strings.Join(cmd, " ") + " failed (" +
			strconv.Itoa(result.ExitCode) + "): " + strings.TrimSpace(result.Stderr))
	}
	return result, nil
}

// Git is one `git -C <repo> …` invocation.
func Git(run Runner, repoPath string, check bool, args ...string) (Result, error) {
	cmd := append([]string{"git", "-C", repoPath}, args...)
	return Run(run, cmd, "", check)
}

// ParsePRList decodes `gh pr list --json` output.
func ParsePRList(stdout string, exitCode int, repo string) ([]map[string]any, error) {
	if exitCode != 0 {
		return nil, ErrRefusal("gh pr list failed for " + repo)
	}
	if strings.TrimSpace(stdout) == "" {
		return nil, nil
	}
	var prs []map[string]any
	if err := json.Unmarshal([]byte(stdout), &prs); err != nil {
		return nil, ErrRefusal("gh pr list for " + repo + " emitted unparseable JSON: " + err.Error())
	}
	return prs, nil
}

// ParseChangedPaths is the PR's changed paths, or nil when the read failed.
//
// ⚠️ **nil, never an empty slice.** An empty list would silently skip the prod-pin path check
// and leave the refusal resting on the title and branch hints alone — a PR that touches a prod
// pin by path would then be rebased. nil says "could not read", which the caller must treat as
// a refusal.
func ParseChangedPaths(stdout string, exitCode int) []string {
	if exitCode != 0 {
		return nil
	}
	paths := make([]string, 0, 8)
	for _, line := range strings.Split(stdout, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			paths = append(paths, trimmed)
		}
	}
	return paths
}

// ScratchRef is the ref namespace the agent fetches PR heads into.
const ScratchRef = "refs/rebase-agent"

// FetchMaster refreshes `origin/master` before the sweep.
//
// ⚠️ **The rebase and the behind-count both read the local remote-tracking ref**, so a stale
// checkout would rebase onto stale master, pass every gate, and still hand out a push line for a
// branch that is behind the real one. Nothing else refreshes this clone between runs, so the
// fetch is the agent's own responsibility.
func FetchMaster(run Runner, repoPath string) error {
	result, err := Git(run, repoPath, false,
		"fetch", "--no-tags", "origin", "+refs/heads/master:refs/remotes/origin/master")
	if err != nil {
		return err
	}
	if result.ExitCode != 0 {
		return ErrRefusal("could not fetch origin/master: " + strings.TrimSpace(result.Stderr))
	}
	return nil
}

// FetchHead fetches the PR head by its `refs/pull/N/head`, which works for fork PRs too, and
// returns the fetched commit.
func FetchHead(run Runner, repoPath string, number int) (string, error) {
	n := strconv.Itoa(number)
	ref := ScratchRef + "/src/" + n
	result, err := Git(run, repoPath, false,
		"fetch", "--no-tags", "origin", "+refs/pull/"+n+"/head:"+ref)
	if err != nil {
		return "", err
	}
	if result.ExitCode != 0 {
		return "", ErrRefusal("could not fetch refs/pull/" + n + "/head: " +
			strings.TrimSpace(result.Stderr))
	}
	rev, err := Git(run, repoPath, true, "rev-parse", ref)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(rev.Stdout), nil
}
