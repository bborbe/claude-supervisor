// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package keepercensus

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// This file is slice 2 of the `keeper-census.py` → Go port: the probes and the
// leg detection (`legs`, `_attention_ask_bin`, `_fleet_session`, `fleet_session`,
// `read_live`, `cadence`, `notify`). The parity rows in
// testdata/probes_golden.jsonl were captured from the Python by
// testdata/capture_probes.py before the port existed.

// LegNames are the legs the census reports on, including the compiled one.
var LegNames = []string{"topic", "goal", "worker"}

// legPatterns detect a keeper leg in the leg files' own text. The branch token
// may be bare (`--branch topic`) or quoted (`"--branch", "topic"`).
var legPatterns = map[string]*regexp.Regexp{
	"topic": regexp.MustCompile(`--branch["',\s]{0,12}topic`),
	"goal":  regexp.MustCompile(`--branch["',\s]{0,12}goal`),
}

const (
	defaultWrapperPath = "/opt/homebrew/bin/claude-wrapper"
	probeTimeout       = 30 * time.Second
	producerID         = "keeper-census"
)

// Runner runs one command line and returns its stdout and whether it exited 0.
type Runner func(argv []string) (stdout string, ok bool)

// Deps are the injectable probe seams. A nil field uses the real probe.
type Deps struct {
	// Run executes a command line and returns stdout and ok (exit 0).
	Run Runner
	// LookPath resolves a binary on PATH.
	LookPath func(name string) (string, bool)
	// Getenv reads an environment variable.
	Getenv func(key string) string
	// LoopState answers a subject's loop state and detail.
	LoopState func(ctx context.Context, subject, branch, vault string) (state, detail string, err error)
}

// DefaultDeps wires the real probes.
func DefaultDeps() Deps {
	return Deps{
		Run:      defaultRun,
		LookPath: lookPath,
		Getenv:   os.Getenv,
		LoopState: func(ctx context.Context, subject, branch, vault string) (string, string, error) {
			probes := pkg.DefaultOwnershipProbes()
			return probes.LoopState(ctx, subject, branch, vault)
		},
	}
}

func (d Deps) withDefaults() Deps {
	if d.Run == nil {
		d.Run = defaultRun
	}
	if d.LookPath == nil {
		d.LookPath = lookPath
	}
	if d.Getenv == nil {
		d.Getenv = os.Getenv
	}
	if d.LoopState == nil {
		d.LoopState = DefaultDeps().LoopState
	}
	return d
}

func lookPath(name string) (string, bool) {
	found, err := exec.LookPath(name)
	if err != nil {
		return "", false
	}
	return found, true
}

// defaultRun executes argv[0] with argv[1:] under the probe timeout.
func defaultRun(argv []string) (string, bool) {
	if len(argv) == 0 {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	//nolint:gosec // argv is built by the caller from fixed flags.
	command := exec.CommandContext(ctx, argv[0], argv[1:]...)
	var stdout strings.Builder
	command.Stdout = &stdout
	command.Stderr = io.Discard
	if err := command.Run(); err != nil {
		return stdout.String(), false
	}
	return stdout.String(), true
}

// wrapperBin is the `claude-wrapper` binary: $CLAUDE_WRAPPER_BIN, else the
// Homebrew install path.
func wrapperBin(getenv func(string) string) string {
	if override := strings.TrimSpace(getenv("CLAUDE_WRAPPER_BIN")); override != "" {
		return override
	}
	return defaultWrapperPath
}

// PluginRoot is the plugin root the leg files live under: CLAUDE_PLUGIN_ROOT,
// falling back to the marketplace clone path.
func PluginRoot() string {
	if root := strings.TrimSpace(os.Getenv("CLAUDE_PLUGIN_ROOT")); root != "" {
		return root
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude", "plugins", "marketplaces", "claude-supervisor")
}

// defaultLegFiles globs every `commands/steps/keepalive*.md` under the plugin
// root — a leg added in a new step file is picked up without editing this list.
func defaultLegFiles() []string {
	matches, err := filepath.Glob(filepath.Join(PluginRoot(), "commands", "steps", "keepalive*.md"))
	if err != nil {
		return nil
	}
	sort.Strings(matches)
	return matches
}

// Legs returns which keeper legs exist, read from the leg files' own text — the
// port of `keeper-census.py`'s `legs(leg_file)`.
//
// ⚠️ No round leg files means the wrapper's keeper owns every tier, not that
// nothing is kept. The round's keep-alive acting leg was retired and the
// wrapper's keep-alive tick is now the sole authority for topic, goal and
// worker. Returning all-false here would make every live session read `unkept`
// and card the whole fleet on every tick.
func Legs(legFile string) map[string]bool {
	if legFile != "" {
		return LegsFromPaths([]string{legFile})
	}
	return LegsFromPaths(defaultLegFiles())
}

// LegsFromPaths is `Legs` over an explicit leg-file list — the test seam for the
// "no leg files" branch.
func LegsFromPaths(paths []string) map[string]bool {
	if len(paths) == 0 {
		state := map[string]bool{}
		for _, name := range LegNames {
			state[name] = true
		}
		return state
	}
	texts := make([]string, 0, len(paths))
	for _, path := range paths {
		texts = append(texts, Read(path))
	}
	text := strings.Join(texts, "\n")
	state := map[string]bool{
		"topic":  legPatterns["topic"].MatchString(text),
		"goal":   legPatterns["goal"].MatchString(text),
		"worker": true,
	}
	return state
}

// AttentionAskBin returns the attention-ask client: $ATTENTION_ASK_BIN, PATH,
// then ~/.local/bin — the port of `keeper-census.py`'s `_attention_ask_bin()`.
func AttentionAskBin(getenv func(string) string, lookPath func(string) (string, bool)) string {
	if override := strings.TrimSpace(getenv("ATTENTION_ASK_BIN")); override != "" {
		return override
	}
	if found, ok := lookPath("attention-ask"); ok && found != "" {
		return found
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "bin", "attention-ask")
}

// ReadLive returns `{sessionId: record}` from the registry, or ok=false when it
// could not be read — the port of `keeper-census.py`'s `read_live()`.
//
// ok=false is a refusal and the caller exits 2: an unreadable registry must
// never render as a fleet with no live sessions, which has the same shape as a
// clean census.
func ReadLive(deps Deps) (map[string]map[string]any, bool) {
	deps = deps.withDefaults()
	argv := []string{wrapperBin(deps.Getenv), "liveness-oracle", "--list", "--json"}
	stdout, ok := deps.Run(argv)
	if !ok {
		return nil, false
	}
	text := stdout
	if text == "" {
		text = "[]"
	}
	var decoded any
	if err := json.Unmarshal([]byte(text), &decoded); err != nil {
		return nil, false
	}
	// ⚠️ `null` decodes into a nil slice without an error — the Python's
	// `{r["sessionId"]: r for r in records}` raises on it and the CLI refuses.
	// A non-list body is a refusal, never an empty registry: an unreadable
	// registry must not render as a fleet with no live sessions.
	items, ok := decoded.([]any)
	if !ok {
		return nil, false
	}
	out := map[string]map[string]any{}
	for _, item := range items {
		record, ok := item.(map[string]any)
		if !ok {
			return nil, false
		}
		sid, _ := record["sessionId"].(string)
		if sid != "" {
			out[sid] = record
		}
	}
	return out, true
}

// FleetSession returns the newest registered fleet manager's session id, or ""
// — the port of `keeper-census.py`'s `fleet_session()`.
func FleetSession(deps Deps) string {
	deps = deps.withDefaults()
	argv := []string{wrapperBin(deps.Getenv), "fleet-keeper", "--fleet-session"}
	stdout, ok := deps.Run(argv)
	if !ok {
		return ""
	}
	return strings.TrimSpace(stdout)
}

// Notify posts one attention card and returns its item id, or "" when the post
// failed — the port of `keeper-census.py`'s `notify()`.
//
// ⚠️ This is a cron script, not a manager session: `--producer-kind cron` is
// what makes attention-controller derive the card's delivery as
// `not_deliverable` instead of `failed` (the target `keeper-census` is not a
// session id) and keeps the answer from being held open waiting for a delivery
// arm that can never run.
func Notify(deps Deps, attentionAsk, dedupKey, payload string, options []string, context string) string {
	deps = deps.withDefaults()
	argv := []string{attentionAsk, "post",
		"--producer-id", producerID, "--producer-kind", "cron",
		"--dedup-key", dedupKey, "--payload", payload}
	if context != "" {
		argv = append(argv, "--context", context)
	}
	for _, option := range options {
		argv = append(argv, "--option", option)
	}
	stdout, _ := deps.Run(argv)
	for _, line := range strings.Split(stdout, "\n") {
		if strings.HasPrefix(line, "ITEM_ID:") {
			item := strings.TrimSpace(strings.TrimPrefix(line, "ITEM_ID:"))
			if item != "" {
				return item
			}
		}
	}
	return ""
}

// branches are the tiers a loop record may carry.
var branches = map[string]bool{"goal": true, "topic": true, "fleet": true, "task": true}

// Cadence returns the manager's loop state, one token — the port of
// `keeper-census.py`'s `cadence(subject, branch, vault)`.
//
// The read is the shared loop probe (`pkg.OwnershipProbes.LoopState`), never a
// second copy: an unrecognised word is UNREADABLE, never INVALID.
func Cadence(ctx context.Context, deps Deps, subject, branch, vault string) string {
	deps = deps.withDefaults()
	if subject == "" || !branches[branch] {
		return pkg.SessionVerdictNone
	}
	state, _, err := deps.LoopState(ctx, subject, branch, vault)
	if err != nil || state == "" {
		return pkg.LoopStateUnreadable
	}
	return state
}
