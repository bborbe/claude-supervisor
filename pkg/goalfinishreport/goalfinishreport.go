// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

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

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/goalclosureread"
	"github.com/bborbe/claude-supervisor/pkg/ownership"
)

const (
	KeeperFleet = "fleet"
	KeeperTopic = "topic"
)

const Undecided = "cannot-tell"

const StopTimeout = 60 * time.Second

var (
	openBoxRE = regexp.MustCompile(`(?m)^[ \t]*-[ \t]*\[( |/)\]`)
)

// VaultAPI is the vault-api surface the finish check reads the goal through:
// the goal rows and a goal page's body. HTTPVaultAPIClient satisfies it.
type VaultAPI interface {
	ListFields(ctx context.Context, kind string, fields []string) ([]pkg.VaultAPIRow, error)
	Page(ctx context.Context, kind, id, vault string) (pkg.VaultAPIPage, error)
}

// goalRowFields is the projection the finish check reads off the goal list.
var goalRowFields = []string{"id", "title", "path", "vault", "status"}

type Resolver interface {
	PagePath(vault, goal, goalsDir string) string
	KeeperAbove(ctx context.Context, vault, goal, topicsDir string) (string, *pkg.Ownership)
	DeclaringTopic(vault, goal, topicsDir string) (topic string, why string)
	// GoalState returns the goal row's status and the page body, read through
	// vault-api.
	GoalState(ctx context.Context, vault, goal, goalsDir string) (string, string, error)
}

type DefaultResolver struct {
	// VaultAPI reads the goal row and body; nil uses the local index.
	VaultAPI VaultAPI
	// Vaults resolves the vault path to its configured vault name; nil uses the
	// local index's vault list.
	Vaults pkg.VaultLister
}

func (DefaultResolver) PagePath(vault, goal, goalsDir string) string {
	return ownership.PagePath(vault, goal, "goal", goalsDir)
}

func (DefaultResolver) KeeperAbove(
	ctx context.Context, vault, goal, topicsDir string,
) (string, *pkg.Ownership) {
	return pkg.KeeperAbove(ctx, pkg.OwnershipProbes{}, vault, goal, topicsDir)
}

func (DefaultResolver) DeclaringTopic(vault, goal, topicsDir string) (string, string) {
	return ownership.DeclaringTopic(vault, goal, topicsDir)
}

// GoalState reads the goal row's status and the goal page's body through
// vault-api. The vault path is resolved to its configured vault name, and a
// vault-api outage is returned as an error — never an empty status, which
// would read as "not finished" and refuse a genuinely finished goal.
func (r DefaultResolver) GoalState(
	ctx context.Context,
	vault, goal, goalsDir string,
) (string, string, error) {
	client := r.VaultAPI
	if client == nil {
		client = pkg.VaultAPIClientFromEnv(pkg.VaultAPIURL())
	}
	lister := r.Vaults
	if lister == nil {
		lister = pkg.NewVaultAPILister(pkg.VaultAPIClientFromEnv(pkg.VaultAPIURL()))
	}
	vaultConfig, err := pkg.VaultForPath(ctx, lister, vault)
	if err != nil {
		return "", "", err
	}
	rows, err := client.ListFields(ctx, "goal", goalRowFields)
	if err != nil {
		return "", "", err
	}
	wantName := strings.ToLower(goal) + ".md"
	dirs := ownership.SubjectDirs["goal"]
	if goalsDir != "" {
		dirs = []string{goalsDir}
	}
	for _, row := range rows {
		if vaultConfig.Name != "" && row.Vault != "" && row.Vault != vaultConfig.Name {
			continue
		}
		rowPath := filepath.FromSlash(row.Path)
		if strings.ToLower(filepath.Base(rowPath)) != wantName {
			continue
		}
		if !goalRowInDirs(vault, filepath.Dir(rowPath), dirs) {
			continue
		}
		page, pageErr := client.Page(ctx, "goal", row.ID, vaultConfig.Name)
		if pageErr != nil {
			return "", "", pageErr
		}
		return row.Status, page.Body, nil
	}
	return "", "", errors.Errorf(ctx, "no goal row for %q in vault %q", goal, vaultConfig.Name)
}

// goalRowInDirs reports whether a row's vault-relative directory is one of the
// candidate goal directories — the goalsDir override or the default goal
// folders — matching the page lookup the disk reader used.
func goalRowInDirs(vault, rowDir string, dirs []string) bool {
	rowDir = filepath.Clean(rowDir)
	root := resolveAbs(vault)
	for _, dir := range dirs {
		base := dir
		if !filepath.IsAbs(base) {
			base = filepath.Join(vault, base)
		}
		rel, err := filepath.Rel(root, resolveAbs(base))
		if err != nil {
			continue
		}
		if filepath.Clean(rel) == rowDir {
			return true
		}
	}
	return false
}

// resolveAbs returns the absolute, symlink-resolved form of path so a relative
// or symlinked --vault and an absolute --goals-dir compare on one footing. A
// path whose leaf does not exist resolves its nearest existing ancestor, so the
// two sides agree on symlinked ancestors like /var → /private/var on macOS.
func resolveAbs(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	rest := ""
	current := abs
	for {
		if resolved, evalErr := filepath.EvalSymlinks(current); evalErr == nil {
			if rest == "" {
				return resolved
			}
			return filepath.Join(resolved, rest)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return abs
		}
		rest = filepath.Join(filepath.Base(current), rest)
		current = parent
	}
}

type Runner interface {
	Run(ctx context.Context, argv []string) (rc int, stdout, stderr string, err error)
}

type ExecRunner struct{}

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

// Finished reports whether the goal is finished: the row's status is
// `completed` and no gating section — `# Success Criteria` or
// `# Definition of Done` — carries an open checkbox. Open rows under
// `# Tasks` or `# Progress` are tracking rows and never hold a goal open
// (the vault's completion rule, matching vault-cli's closure gate). The
// status comes from the vault-api row and the body from the page endpoint —
// this package parses no frontmatter.
func Finished(status, body string) bool {
	return strings.TrimSpace(status) == "completed" && !hasOpenGatingBox(body)
}

// hasOpenGatingBox reports whether the goal body carries an open box that
// refuses the stand-down. Fenced code blocks are stripped first and the gating
// sections are read with pkg/goalclosureread's section reader, so a `# ` line
// inside a fence cannot truncate a section and an unterminated fence fails
// closed. When neither gating heading is recognised the check falls back to
// counting every open box in the body — the same fail-closed fallback the
// gated disk probe uses (pkg/goalcondition/goalcondition.go) — so a page with a
// missing, `##` or differently-cased heading never reads as finished.
func hasOpenGatingBox(body string) bool {
	stripped, fencedOK := goalclosureread.StripFences(body)
	if !fencedOK {
		return true
	}
	sc := goalclosureread.SectionOf(&stripped, "Success Criteria", false)
	dod := goalclosureread.SectionOf(&stripped, "Definition of Done", false)
	if sc == nil && dod == nil {
		return openBoxRE.MatchString(stripped)
	}
	return (sc != nil && sc.Open > 0) || (dod != nil && dod.Open > 0)
}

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
