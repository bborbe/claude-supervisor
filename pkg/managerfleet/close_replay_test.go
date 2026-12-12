// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

// closeFixture is one captured oracle.
type closeFixture struct {
	Args            []string       `json:"args"`
	Env             map[string]any `json:"env"`
	StdoutFirstLine string         `json:"stdout_first_line"`
	StdoutTokens    []string       `json:"stdout_tokens"`
	ExitCode        int            `json:"exit_code"`
}

// replayableGuards are the fixtures the close path implements. Every captured
// token is here: the guard sequence and the close itself both run in Go, so a
// fixture that needed the script would be a port that is not finished.
var replayableGuards = map[string]bool{
	"unknown-session-id": true,
	"ambiguous-pid":      true,
	"held-session":       true,
	"busy-target":        true,
	"not-self":           true,
	"dirty-worktree":     true,
	"gate-held":          true,
	"self-close":         true,
	"plain-close":        true,
	"task-unresolved":    true,
	"task-not-terminal":  true,
	"unanchored-closed":  true,
	"live-workers":       true,
	"liveness-unknown":   true,
	"unregistered-live":  true,
	"gate-uncarded":      true,
}

var _ = ginkgo.Describe("an unwired close", func() {
	// Skipping a missing seam would run the close with its task and liveness
	// guards disabled — a close that looks guarded and is not.
	ginkgo.It("refuses rather than running with its guards disabled", func() {
		verdict := managerfleet.RunClose(context.Background(), managerfleet.CloseDeps{}, "sid", true, false)
		gomega.Expect(verdict.Token).To(gomega.Equal(managerfleet.TokenNotWired))
		gomega.Expect(verdict.ExitCode).To(gomega.Equal(1))
	})
})

var _ = ginkgo.Describe("replaying the captured close fixtures", func() {
	dir := "../../pkg/managerfleet/testdata/close"

	entries, err := os.ReadDir(dir)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())

	for _, file := range entries {
		name := strings.TrimSuffix(file.Name(), ".json")
		if !replayableGuards[name] {
			continue
		}
		file, name := file, name
		ginkgo.It("reproduces "+name, func() {
			raw, err := os.ReadFile(filepath.Join(dir, file.Name()))
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			var fixture closeFixture
			gomega.Expect(json.Unmarshal(raw, &fixture)).To(gomega.Succeed())

			root := ginkgo.GinkgoT().TempDir()
			deps := materializeCloseFixture(root, fixture.Env)

			args := make([]string, len(fixture.Args))
			for i, arg := range fixture.Args {
				args[i] = strings.ReplaceAll(arg, "{root}", root)
			}
			sessionID, dryRun, self := parseReplayArgs(args)
			deps.Lister = buildFixtureLister(fixture.Env, sessionID)
			verdict := managerfleet.RunClose(context.Background(), deps, sessionID, dryRun, self)

			gomega.Expect(verdict.ExitCode).To(gomega.Equal(fixture.ExitCode),
				"exit code for %s", name)

			lines := verdict.Lines
			if len(lines) == 0 && verdict.Token != "" {
				lines = []string{verdict.Token}
			}
			gomega.Expect(lines).NotTo(gomega.BeEmpty(), "stdout for %s", name)
			// The header embeds a live pid, so it is normalized on both sides — a
			// byte-exact compare of a header line can never pass twice.
			gomega.Expect(normalizePID(lines[0])).To(gomega.Equal(fixture.StdoutFirstLine),
				"first line for %s", name)
			for _, token := range fixture.StdoutTokens {
				gomega.Expect(lines).To(gomega.ContainElement(token),
					"token %q for %s", token, name)
			}
		})
	}
})

// The closer main_jobs.go builds is NewInProcessCloser, so the fixtures are
// replayed through that constructor — not a test-only path — with every Python
// interpreter made unreachable: a surviving shell-out would fail here rather than
// pass. The refusals are the ones whose guards run before any git probe, so the
// stripped PATH cannot change the verdict.
var _ = ginkgo.Describe("replaying a fixture through the production closer", func() {
	dir := "../../pkg/managerfleet/testdata/close"

	ginkgo.DescribeTable("reports the captured refusal",
		func(name string) {
			// No python on PATH and an empty HOME: the daemon reaches Python by
			// absolute path, so PATH alone is not the proof — the proof is that the
			// close path names no interpreter at all (SC2's grep).
			ginkgo.GinkgoT().Setenv("PATH", "/usr/bin:/bin")
			ginkgo.GinkgoT().Setenv("HOME", ginkgo.GinkgoT().TempDir())

			raw, err := os.ReadFile(filepath.Join(dir, name+".json"))
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			var fixture closeFixture
			gomega.Expect(json.Unmarshal(raw, &fixture)).To(gomega.Succeed())

			root := ginkgo.GinkgoT().TempDir()
			deps := materializeCloseFixture(root, fixture.Env)
			sessionID, _, _ := parseReplayArgs(fixture.Args)
			deps.Lister = buildFixtureLister(fixture.Env, sessionID)

			refusal, detail, err := managerfleet.NewInProcessCloser(deps).Close(context.Background(), sessionID)

			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(refusal).To(gomega.Equal(fixture.StdoutFirstLine), "detail: %s", detail)
			gomega.Expect(detail).NotTo(gomega.BeEmpty())
		},
		ginkgo.Entry("unknown-session-id", "unknown-session-id"),
		ginkgo.Entry("ambiguous-pid", "ambiguous-pid"),
		ginkgo.Entry("held-session", "held-session"),
		ginkgo.Entry("busy-target", "busy-target"),
	)
})

// pidPattern is the environment-dependent pid in the close header.
var pidPattern = regexp.MustCompile(`pid \d+`)

// normalizePID replaces the live pid with the fixture's placeholder.
func normalizePID(line string) string {
	return pidPattern.ReplaceAllString(line, "pid <pid>")
}

// parseReplayArgs mirrors closeworker.ParseArgs for the subset the fixtures use.
func parseReplayArgs(args []string) (sessionID string, dryRun, self bool) {
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--dry-run":
			dryRun = true
		case "--self":
			self = true
		case "--sessions-dir":
			i++
		default:
			if sessionID == "" {
				sessionID = strings.TrimSpace(args[i])
			}
		}
	}
	return sessionID, dryRun, self
}

// materializeCloseFixture rebuilds a fixture's `env` on disk and returns the deps.
func materializeCloseFixture(root string, env map[string]any) managerfleet.CloseDeps {
	registryDir := filepath.Join(root, "registry")
	gomega.Expect(os.MkdirAll(registryDir, 0o755)).To(gomega.Succeed())

	if env["dirty_repo"] == true {
		makeDirtyRepo(filepath.Join(root, "dirtyrepo"))
	}

	pids := map[string]int{"{{PID}}": os.Getpid(), "{{PID2}}": os.Getppid()}
	if registry, ok := env["registry"].(map[string]any); ok {
		for name, raw := range registry {
			record, isObj := raw.(map[string]any)
			gomega.Expect(isObj).To(gomega.BeTrue(), "registry record %s", name)
			// `{root}` is substituted inside record values too — a `cwd` left
			// literal points at a path that does not exist, and the worktree probe
			// then reports `unknown` instead of `dirty`.
			for key, value := range record {
				if text, isStr := value.(string); isStr {
					record[key] = strings.ReplaceAll(text, "{root}", root)
				}
			}
			if placeholder, isStr := record["pid"].(string); isStr {
				record["pid"] = pids[placeholder]
			}
			blob, err := json.Marshal(record)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(os.WriteFile(filepath.Join(registryDir, name), blob, 0o600)).To(gomega.Succeed())
		}
	}

	deps := managerfleet.CloseDeps{
		RegistryDir: registryDir,
		ProjectsDir: filepath.Join(root, "projects"),
		Store:       emptyStore,
		Anchor:      buildFixtureAnchor(env),
	}
	if holds, ok := env["holds"]; ok {
		blob, err := json.Marshal(holds)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		deps.HoldStore = filepath.Join(root, "holds.json")
		gomega.Expect(os.WriteFile(deps.HoldStore, blob, 0o600)).To(gomega.Succeed())
	}
	if own, ok := env["own_session_id"].(string); ok {
		deps.SelfSessionID = own
	}
	if projects, ok := env["projects"].(map[string]any); ok {
		for rel, content := range projects {
			path := filepath.Join(root, "projects", rel)
			gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
			text, _ := content.(string)
			gomega.Expect(os.WriteFile(path, []byte(text), 0o600)).To(gomega.Succeed())
		}
	}
	return deps
}

// makeDirtyRepo builds a git repo with one tracked change.
func makeDirtyRepo(dir string) {
	gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
	path := filepath.Join(dir, "f.txt")
	gomega.Expect(os.WriteFile(path, []byte("tracked\n"), 0o600)).To(gomega.Succeed())
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "f.txt"},
		{"-c", "user.email=a@b", "-c", "user.name=a", "commit", "-qm", "init"},
	} {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		gomega.Expect(err).NotTo(gomega.HaveOccurred(), "git %v: %s", args, out)
	}
	gomega.Expect(os.WriteFile(path, []byte("tracked\nchanged\n"), 0o600)).To(gomega.Succeed())
}

// fixtureLister answers the liveness guard from a fixture's env.
type fixtureLister struct {
	workers []string
	known   bool
}

func (f fixtureLister) LiveWorkers(context.Context, string) ([]string, bool) {
	return f.workers, f.known
}

// buildFixtureLister derives the live-worker answer from the fixture: an
// unreachable store is `known=false`, and a ledger row whose spawn edge names
// this session is one live worker.
func buildFixtureLister(env map[string]any, sessionID string) managerfleet.LiveWorkerLister {
	if _, unreachable := env["store_url"]; unreachable {
		return fixtureLister{known: false}
	}
	store, _ := env["store"].(map[string]any)
	rows, _ := store["/api/1.0/session-ledger"].([]any)
	var workers []string
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		if row["spawner_session_id"] != sessionID {
			continue
		}
		if child, ok := row["session_id"].(string); ok {
			workers = append(workers, child)
		}
	}
	return fixtureLister{workers: workers, known: true}
}

// emptyStore is a store with no open cards, so a headless gate is unanswerable.
func emptyStore(path string) (any, error) {
	if strings.HasPrefix(path, "/api/1.0/attention?limit=") {
		return []any{}, nil
	}
	return nil, nil
}

// fixtureAnchor answers the anchor facts from a fixture's `env`.
type fixtureAnchor struct {
	carried  map[string]bool
	open     map[string]bool
	uncarded map[string]bool
	complete bool
}

func (f fixtureAnchor) Sessions(context.Context) (map[string]bool, bool) {
	return f.carried, f.complete
}

func (f fixtureAnchor) Open(_ context.Context, sessionID string) bool {
	return f.open[sessionID]
}

func (f fixtureAnchor) GateUncarded(_ context.Context, sessionID string) bool {
	return f.uncarded[sessionID]
}

// buildFixtureAnchor derives the anchor facts from the fixture's vault config and
// task files. A vault whose `tasks_dir` is null contributes nothing, which is the
// unproven case — the search covered nothing.
func buildFixtureAnchor(env map[string]any) managerfleet.AnchorReader {
	config, _ := env["vault_config"].([]any)
	complete := len(config) > 0
	for _, raw := range config {
		entry, _ := raw.(map[string]any)
		if entry["tasks_dir"] == nil {
			complete = false
		}
	}
	carried := map[string]bool{}
	open := map[string]bool{}
	uncarded := map[string]bool{}
	if vaults, ok := env["vaults"].(map[string]any); ok {
		for _, content := range vaults {
			text, _ := content.(string)
			sessionID, status := frontmatterSessionStatus(text)
			if sessionID == "" {
				continue
			}
			carried[sessionID] = true
			switch status {
			case "completed", "aborted", "hold":
				// Terminal: the task permits the close.
			default:
				open[sessionID] = true
				uncarded[sessionID] = gateDeclared(text) && !cardRecorded(text)
			}
		}
	}
	return fixtureAnchor{carried: carried, open: open, uncarded: uncarded, complete: complete}
}

// gateDeclared is `gate_declared()`: a task checkbox naming a
// production-touching step.
func gateDeclared(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "- [ ] ") && strings.Contains(trimmed, "⚠️ production-touching") {
			return true
		}
	}
	return false
}

// cardIDPattern is the 32-hex attention card id.
var cardIDPattern = regexp.MustCompile(`[0-9a-f]{32}`)

// cardRecorded is `card_recorded()`: a card id in the page, by either convention.
func cardRecorded(text string) bool {
	return cardIDPattern.MatchString(text)
}

// frontmatterSessionStatus reads the two keys the guards need.
func frontmatterSessionStatus(text string) (string, string) {
	if !strings.HasPrefix(text, "---") {
		return "", ""
	}
	end := strings.Index(text[3:], "\n---")
	if end < 0 {
		return "", ""
	}
	var sessionID, status string
	for _, line := range strings.Split(text[3:3+end], "\n") {
		line = strings.TrimSpace(line)
		if value, ok := strings.CutPrefix(line, "claude_session_id:"); ok {
			sessionID = strings.TrimSpace(value)
		}
		if value, ok := strings.CutPrefix(line, "status:"); ok {
			status = strings.TrimSpace(value)
		}
	}
	return sessionID, status
}
