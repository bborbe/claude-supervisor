// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package rebaseagent

import (
	"strconv"
	"strings"
)

// MaxRebaseStops bounds the conflict loop.
const MaxRebaseStops = 100

// ChangelogName is the one path the loop may resolve automatically.
const ChangelogName = "CHANGELOG.md"

// RebaseDeps are the operations the loop needs, injected so every abort path is testable.
type RebaseDeps struct {
	Git              func(repoPath string, check bool, env map[string]string, args ...string) (Result, error)
	ChangelogDelta   func(repoPath, baseSHA, headSHA string) (bullets []string, nonBullet bool, err error)
	ResolveChangelog func(scratch string, bullets []string) error
}

// RebaseOntoMaster rebases the scratch clone onto origin/master and returns the base SHA.
//
// ⚠️ **Every failure path aborts the rebase before returning.** A rebase left mid-flight is a
// worse outcome than a refusal: the next round would find a repository that cannot be inspected
// and cannot be safely re-run.
//
// The five aborts, in the order they are checked:
//  1. the loop does not converge within MaxRebaseStops;
//  2. the rebase failed with no conflicted path (a broken invocation, not a conflict);
//  3. a conflict outside CHANGELOG.md — content this agent must not touch;
//  4. a CHANGELOG conflict where the branch does more than add bullets, because reconstruction
//     would discard that edit;
//  5. the resolution itself refused.
func RebaseOntoMaster(
	deps RebaseDeps,
	scratch, repoPath, headSHA string,
) (string, error) {
	base, err := deps.Git(repoPath, true, nil, "rev-parse", "origin/master")
	if err != nil {
		return "", err
	}
	baseSHA := strings.TrimSpace(base.Stdout)
	bullets, nonBullet, err := deps.ChangelogDelta(repoPath, baseSHA, headSHA)
	if err != nil {
		return "", err
	}

	editorEnv := map[string]string{"GIT_EDITOR": "true", "GIT_SEQUENCE_EDITOR": "true"}
	proc, err := deps.Git(scratch, false, editorEnv, "rebase", "origin/master")
	if err != nil {
		return "", err
	}

	stops := 0
	for proc.ExitCode != 0 {
		stops++
		if stops > MaxRebaseStops {
			abort(deps, scratch)
			return "", ErrRefusal("rebase did not converge after " +
				strconv.Itoa(MaxRebaseStops) + " stops")
		}
		conflicted := conflictedPaths(deps, scratch)
		if len(conflicted) == 0 {
			abort(deps, scratch)
			return "", ErrRefusal("rebase failed without a conflicted path: " +
				strings.TrimSpace(proc.Stderr))
		}
		var genuine []string
		for _, path := range conflicted {
			if path != ChangelogName {
				genuine = append(genuine, path)
			}
		}
		if len(genuine) > 0 {
			abort(deps, scratch)
			return "", ErrRefusal("content conflict in " + strings.Join(genuine, ", "))
		}
		if nonBullet {
			abort(deps, scratch)
			return "", ErrRefusal(
				"CHANGELOG.md conflict, and the branch does more than add bullets " +
					"(an edit outside `- ` lines would be discarded by reconstruction)")
		}
		if err := deps.ResolveChangelog(scratch, bullets); err != nil {
			abort(deps, scratch)
			return "", err
		}
		proc, err = deps.Git(scratch, false, editorEnv, "rebase", "--continue")
		if err != nil {
			abort(deps, scratch)
			return "", err
		}
	}
	return baseSHA, nil
}

// conflictedPaths is the unmerged paths, non-blank.
func conflictedPaths(deps RebaseDeps, scratch string) []string {
	result, err := deps.Git(scratch, false, nil, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil
	}
	var paths []string
	for _, line := range strings.Split(result.Stdout, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			paths = append(paths, trimmed)
		}
	}
	return paths
}

// abort runs `git rebase --abort`, ignoring its own outcome — the refusal is what the caller
// needs to see, not the abort's status.
func abort(deps RebaseDeps, scratch string) {
	_, _ = deps.Git(scratch, false, nil, "rebase", "--abort")
}
