// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package goalfinishreport is the Go port of `scripts/goal-finish-report.py`: a
// finished goal manager reports UP the chain, then stands itself down.
package goalfinishreport

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/ownership"
)

// Tiers returned by the resolver.
const (
	KeeperFleet = "fleet"
	KeeperTopic = "topic"
)

// Undecided is `report-to:` when the topic rung could not be decided.
const Undecided = "cannot-tell"

// StopTimeout is the seconds the stand-down verb may take.
const StopTimeout = 60 * time.Second

var (
	statusRE  = regexp.MustCompile(`(?m)^status:[ \t]*["']?([A-Za-z_-]+)`)
	openBoxRE = regexp.MustCompile(`(?m)^[ \t]*-[ \t]*\[( |/)\]`)
)

// Resolver is the ownership surface the report target reads.
type Resolver interface {
	PagePath(vault, goal, goalsDir string) string
	KeeperAbove(ctx context.Context, vault, goal, topicsDir string) (string, *pkg.Ownership)
	DeclaringTopic(vault, goal, topicsDir string) (topic string, why string)
}

// DefaultResolver wires the Go ownership package.
type DefaultResolver struct{}

// PagePath returns the goal page path, or "" when it does not exist.
func (DefaultResolver) PagePath(vault, goal, goalsDir string) string {
	return ownership.PagePath(vault, goal, "goal", goalsDir)
}

// KeeperAbove returns the manager above the goal — its declaring topic, else the fleet.
func (DefaultResolver) KeeperAbove(
	ctx context.Context, vault, goal, topicsDir string,
) (string, *pkg.Ownership) {
	return pkg.KeeperAbove(ctx, pkg.OwnershipProbes{}, vault, goal, topicsDir)
}

// DeclaringTopic returns the topic declaring the goal, or why it could not be read.
func (DefaultResolver) DeclaringTopic(vault, goal, topicsDir string) (string, string) {
	return ownership.DeclaringTopic(vault, goal, topicsDir)
}

// Runner runs one child command and returns its exit code and captured streams.
type Runner interface {
	Run(ctx context.Context, argv []string) (rc int, stdout, stderr string, err error)
}

// ExecRunner runs commands with a bounded timeout.
type ExecRunner struct{}

// Run executes argv and captures stdout and stderr.
func (ExecRunner) Run(
	ctx context.Context, argv []string,
) (int, string, string, error) {
	if len(argv) == 0 {
		return 1, "", "", fmt.Errorf("empty command")
	}
	runCtx, cancel := context.WithTimeout(ctx, StopTimeout)
	defer cancel()
	//nolint:gosec // argv is built from fixed literals plus the vault/goal values.
	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	rc := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			rc = exitErr.ExitCode()
		} else {
			return 1, stdout.String(), stderr.String(), err
		}
	}
	return rc, stdout.String(), stderr.String(), nil
}

// frontmatter mirrors owner.py's frontmatter: the block between the leading
// `---` and the next `\n---`, or "" when the page has none.
func frontmatter(text string) string {
	if !strings.HasPrefix(text, "---") {
		return ""
	}
	end := strings.Index(text[3:], "\n---")
	if end < 0 {
		return ""
	}
	return text[3 : 3+end]
}

// Finished reports whether the goal page is finished: `status: completed` in
// the frontmatter AND zero open boxes anywhere on the page.
func Finished(text string) bool {
	match := statusRE.FindStringSubmatch(frontmatter(text))
	return len(match) == 2 && match[1] == "completed" && !openBoxRE.MatchString(text)
}

// ReportTarget returns (tier, subject, session, why) — where a finished goal
// manager reports, one rung up.
func ReportTarget(
	ctx context.Context, resolver Resolver, vault, goal, topicsDir string,
) (string, string, string, string) {
	tier, own := resolver.KeeperAbove(ctx, vault, goal, topicsDir)
	if tier == KeeperFleet {
		return KeeperFleet, "Fleet Manager", "", ""
	}
	subject, why := resolver.DeclaringTopic(vault, goal, topicsDir)
	if why != "" {
		subject = ""
	}
	if subject == "" {
		subject = "(declaring topic)"
	}
	if tier == KeeperTopic && own != nil && own.IsOwner() && own.SessionID != "" {
		return tier, subject, own.SessionID, ""
	}
	var reason string
	if own == nil {
		reason = fmt.Sprintf("the resolver named tier '%s' with no ownership answer", tier)
	} else {
		reason = fmt.Sprintf("%s (%s: %s)", own.Verdict, own.Reason, own.Describe())
		if own.Detail != "" {
			reason += "; " + own.Detail
		}
	}
	return Undecided, subject, "", reason
}

// wrapperPath is the `claude-wrapper` binary the stand-down verb calls.
func wrapperPath() string {
	if value := os.Getenv("CLAUDE_WRAPPER_BIN"); value != "" {
		return value
	}
	return "/opt/homebrew/bin/claude-wrapper"
}

func nonEmptyLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

// StandDown runs `manager-liveness --stop --branch goal` and returns
// (exit code, message).
func StandDown(ctx context.Context, runner Runner, goal string) (int, string) {
	rc, stdout, stderr, err := runner.Run(ctx, []string{
		wrapperPath(), "manager-liveness", "--stop", "--subject", goal, "--branch", "goal",
	})
	if err != nil {
		return 1, fmt.Sprintf("the stand-down verb could not run (%v)", err)
	}
	lines := nonEmptyLines(stderr + stdout)
	if rc != 0 {
		refusal := nonEmptyLines(stderr)
		if len(refusal) == 0 {
			refusal = lines
		}
		if len(refusal) == 0 {
			refusal = []string{"no output"}
		}
		return rc, strings.TrimSpace(refusal[len(refusal)-1])
	}
	if len(lines) == 0 {
		return 0, ""
	}
	return 0, strings.TrimSpace(lines[len(lines)-1])
}

func realPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return abs
	}
	return resolved
}

// VaultName maps an absolute vault root to its registered name; a name or an
// unresolvable path is returned as given.
func VaultName(ctx context.Context, runner Runner, vault string) string {
	if vault == "" || !filepath.IsAbs(vault) {
		return vault
	}
	rc, stdout, _, err := runner.Run(ctx, []string{
		"vault-cli", "config", "list", "--output", "json",
	})
	if err != nil || rc != 0 {
		return vault
	}
	var entries []struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(stdout), &entries); err != nil {
		return vault
	}
	target := realPath(vault)
	for _, entry := range entries {
		if entry.Path == "" {
			continue
		}
		if realPath(entry.Path) == target && entry.Name != "" {
			return entry.Name
		}
	}
	return vault
}

// ClearRunning clears the goal page's `running` field; "" on success.
func ClearRunning(ctx context.Context, runner Runner, goal, vault string) string {
	rc, stdout, stderr, err := runner.Run(ctx, []string{
		"vault-cli", "--vault", VaultName(ctx, runner, vault), "goal", "set", "--",
		goal, "running", "false",
	})
	if err != nil {
		return fmt.Sprintf("vault-cli could not run (%v)", err)
	}
	if rc != 0 {
		detail := nonEmptyLines(stderr)
		if len(detail) == 0 {
			detail = nonEmptyLines(stdout)
		}
		if len(detail) == 0 {
			return fmt.Sprintf("exit %d", rc)
		}
		return strings.TrimSpace(detail[len(detail)-1])
	}
	return ""
}
