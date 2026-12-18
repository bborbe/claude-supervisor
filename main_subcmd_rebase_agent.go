// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/rebaseagent"
)

// `claude-wrapper rebase-agent` — rebases every behind-master open PR in a scratch worktree,
// verifies the result, and never pushes. Ported from the Python member it replaced.
//
// ⚠️ The `.py` stays until the SC2/SC3 evidence is quoted.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("rebase-agent", func(argv []string) int {
		return rebaseagent.Main(argv, rebaseAgentDeps())
	})
}

// rebaseAgentDeps wires the sweep to the live system.
func rebaseAgentDeps() rebaseagent.MainDeps {
	home, _ := os.UserHomeDir()
	runner := rebaseAgentRunner()
	return rebaseagent.MainDeps{
		Stdout:   os.Stdout,
		Stderr:   os.Stderr,
		Env:      os.Getenv,
		Now:      time.Now,
		Home:     home,
		StateDir: filepath.Join(home, ".local", "state", "claude-supervisor", "rebase-agent"),
		ReadFile: func(path string) (string, error) {
			raw, err := os.ReadFile(path)
			return string(raw), err
		},
		ListPRs: func(cfg rebaseagent.Repo) ([]rebaseagent.PR, error) {
			out, _, code, err := runner(
				[]string{"gh", "pr", "list", "--repo", cfg.Repo, "--state", "open",
					"--limit", "100", "--json",
					"number,title,headRefName,mergeable,mergeStateStatus,isDraft," +
						"reviewDecision,headRepository"},
				"",
			)
			if err != nil {
				return nil, err
			}
			var raw []struct {
				Number           int    `json:"number"`
				Title            string `json:"title"`
				HeadRefName      string `json:"headRefName"`
				Mergeable        string `json:"mergeable"`
				MergeStateStatus string `json:"mergeStateStatus"`
				IsDraft          bool   `json:"isDraft"`
				ReviewDecision   string `json:"reviewDecision"`
				HeadRepository   struct {
					NameWithOwner string `json:"nameWithOwner"`
				} `json:"headRepository"`
			}
			if code != 0 {
				return nil, rebaseagent.ErrRefusal("gh pr list failed for " + cfg.Repo)
			}
			if strings.TrimSpace(out) == "" {
				return nil, nil
			}
			if err := json.Unmarshal([]byte(out), &raw); err != nil {
				return nil, rebaseagent.ErrRefusal("gh pr list emitted unparseable JSON")
			}
			prs := make([]rebaseagent.PR, 0, len(raw))
			for _, pr := range raw {
				prs = append(prs, rebaseagent.PR{
					Number: pr.Number, HeadRef: pr.HeadRefName, Title: pr.Title,
					HeadRepo: pr.HeadRepository.NameWithOwner, IsDraft: pr.IsDraft,
					Review: pr.ReviewDecision, MergeState: pr.MergeStateStatus,
					Mergeable: pr.Mergeable,
				})
			}
			return prs, nil
		},
		FetchMaster: func(cfg rebaseagent.Repo) error {
			_, _, code, err := runner(
				[]string{"git", "-C", cfg.Path, "fetch", "--no-tags", "origin",
					"+refs/heads/master:refs/remotes/origin/master"}, "")
			if err != nil {
				return err
			}
			if code != 0 {
				return rebaseagent.ErrRefusal("could not fetch origin/master for " + cfg.Repo)
			}
			return nil
		},
		Process: func(cfg rebaseagent.Repo, pr rebaseagent.PR) rebaseagent.Row {
			return rebaseagent.ProcessPR(rebaseAgentProcessDeps(runner, cfg), cfg, pr, false)
		},
	}
}

// rebaseAgentRunner runs one command and returns its streams and exit code.
func rebaseAgentRunner() func(cmd []string, cwd string) (string, string, int, error) {
	return func(cmd []string, cwd string) (string, string, int, error) {
		var stdout, stderr strings.Builder
		c := exec.Command(cmd[0], cmd[1:]...)
		if cwd != "" {
			c.Dir = cwd
		}
		c.Stdout = &stdout
		c.Stderr = &stderr
		err := c.Run()
		code := 0
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
			err = nil
		}
		return stdout.String(), stderr.String(), code, err
	}
}

// rebaseAgentProcessDeps wires one PR's verdict.
func rebaseAgentProcessDeps(
	runner func(cmd []string, cwd string) (string, string, int, error),
	cfg rebaseagent.Repo,
) rebaseagent.ProcessDeps {
	git := func(repoPath string, args ...string) (string, string, int, error) {
		return runner(append([]string{"git", "-C", repoPath}, args...), "")
	}
	env := os.Getenv
	return rebaseagent.ProcessDeps{
		Env: env,
		Now: time.Now(),
		DirExists: func(path string) bool {
			info, err := os.Stat(path)
			return err == nil && info.IsDir()
		},
		ChangedPaths: func(number int) []string {
			out, _, code, err := runner([]string{"gh", "pr", "view", strconv.Itoa(number),
				"--repo", cfg.Repo, "--json", "files", "--jq", ".files[].path"}, "")
			if err != nil {
				return nil
			}
			return rebaseagent.ParseChangedPaths(out, code)
		},
		FetchHead: func(number int) (string, error) {
			ref := rebaseagent.ScratchRef + "/src/" + strconv.Itoa(number)
			_, _, code, err := git(cfg.Path, "fetch", "--no-tags", "origin",
				"+refs/pull/"+strconv.Itoa(number)+"/head:"+ref)
			if err != nil {
				return "", err
			}
			if code != 0 {
				return "", rebaseagent.ErrRefusal("could not fetch refs/pull/" +
					strconv.Itoa(number) + "/head")
			}
			out, _, _, err := git(cfg.Path, "rev-parse", ref)
			return strings.TrimSpace(out), err
		},
		Behind: func(headSHA string) (int, error) {
			out, _, code, err := git(cfg.Path, "rev-list", "--count", headSHA+"..origin/master")
			if err != nil || code != 0 {
				return 0, rebaseagent.ErrRefusal("could not count behind commits")
			}
			n, _ := strconv.Atoi(strings.TrimSpace(out))
			return n, nil
		},
		Mkdtemp: func() (string, error) { return os.MkdirTemp("", "rebase-agent-") },
		WorktreeAdd: func(scratch, headSHA string) error {
			_, _, code, err := git(cfg.Path, "worktree", "add", "--detach", scratch, headSHA)
			if err != nil {
				return err
			}
			if code != 0 {
				return rebaseagent.ErrRefusal("could not create scratch worktree")
			}
			return nil
		},
		WorktreeDrop: func(scratch string) {
			_, _, _, _ = git(cfg.Path, "worktree", "remove", "--force", scratch)
			_ = os.RemoveAll(scratch)
			_, _, _, _ = git(cfg.Path, "worktree", "prune")
		},
		Rebase: func(scratch, headSHA string) (string, error) {
			return rebaseagent.RebaseOntoMaster(rebaseagent.RebaseDeps{
				Git: func(repoPath string, check bool, e map[string]string, args ...string) (rebaseagent.Result, error) {
					out, errOut, code, err := git(repoPath, args...)
					return rebaseagent.Result{Stdout: out, Stderr: errOut, ExitCode: code}, err
				},
				ChangelogDelta: func(repoPath, base, head string) ([]string, bool, error) {
					out, _, _, err := git(repoPath, "diff", base+"..."+head, "--", "CHANGELOG.md")
					if err != nil {
						return nil, false, err
					}
					added, other := rebaseagent.ParseChangelogDelta(out)
					return added, other, nil
				},
				ResolveChangelog: func(s string, bullets []string) error {
					return rebaseagent.ResolveChangelog(
						func(cmd []string, cwd string) (rebaseagent.Result, error) {
							out, errOut, code, err := runner(cmd, cwd)
							return rebaseagent.Result{Stdout: out, Stderr: errOut, ExitCode: code}, err
						},
						s, bullets,
						func(path, content string) error {
							return os.WriteFile(path, []byte(content), 0o644)
						})
				},
			}, scratch, cfg.Path, headSHA)
		},
		Delta: func(baseSHA, headSHA string) ([]string, error) {
			out, _, _, err := git(cfg.Path, "diff", baseSHA+"..."+headSHA, "--", "CHANGELOG.md")
			if err != nil {
				return nil, err
			}
			added, _ := rebaseagent.ParseChangelogDelta(out)
			return added, nil
		},
		GateLinear: func() string {
			out, _, _, _ := git(cfg.Path, "log", "--merges", "--oneline", "origin/master..HEAD")
			return rebaseagent.GateLinear(out)
		},
		GateHeadingGuard: func() string {
			out, _, _, _ := git(cfg.Path, "diff", "origin/master", "--", "CHANGELOG.md")
			return rebaseagent.GateHeadingGuard(out)
		},
		GateDroppedBullet: func() string {
			out, _, _, _ := git(cfg.Path, "diff", "origin/master", "--", "CHANGELOG.md")
			return rebaseagent.GateDroppedBullet(out)
		},
		GatePlacement: func(bullets []string) string {
			raw, err := os.ReadFile(filepath.Join(cfg.Path, "CHANGELOG.md"))
			if err != nil {
				return "placement: CHANGELOG.md unreadable"
			}
			return rebaseagent.GatePlacement(string(raw), bullets)
		},
		GateSingleUnrel: func() string {
			raw, err := os.ReadFile(filepath.Join(cfg.Path, "CHANGELOG.md"))
			if err != nil {
				return "CHANGELOG.md unreadable"
			}
			maintainer, err := os.ReadFile(filepath.Join(cfg.Path, ".maintainer.yaml"))
			if err != nil {
				return rebaseagent.GateSingleUnreleased(string(raw))
			}
			if rebaseagent.FromCommits(string(maintainer)) {
				return ""
			}
			return rebaseagent.GateSingleUnreleased(string(raw))
		},
		GateNoop: func() string {
			out, _, _, _ := git(cfg.Path, "rev-list", "--count", "origin/master..HEAD")
			return rebaseagent.GateNoop(out)
		},
		NewSHA: func(scratch string) (string, error) {
			out, _, _, err := git(scratch, "rev-parse", "HEAD")
			return strings.TrimSpace(out), err
		},
		UpdateRef: func(number int, sha string) error {
			_, _, code, err := git(cfg.Path, "update-ref",
				rebaseagent.ScratchRef+"/pr/"+strconv.Itoa(number), sha)
			if err != nil {
				return err
			}
			if code != 0 {
				return rebaseagent.ErrRefusal("could not update the scratch ref")
			}
			return nil
		},
		PublishBundle: func(repo string, number int) (string, error) {
			path := rebaseagent.BundlePath(env, repo, number)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return "", err
			}
			_, _, code, err := git(cfg.Path, "bundle", "create", path,
				"origin/master.."+rebaseagent.ScratchRef+"/pr/"+strconv.Itoa(number))
			if err != nil {
				return "", err
			}
			if code != 0 {
				return "", rebaseagent.ErrRefusal("could not create the bundle")
			}
			return path, nil
		},
		PushLine: func(operatorPath, branch, headSHA string, number int, bundle string) string {
			return rebaseagent.PushLine(env, operatorPath, branch, headSHA, number, bundle)
		},
	}
}
