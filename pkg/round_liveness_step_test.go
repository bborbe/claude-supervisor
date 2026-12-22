// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Ported from the former scripts/tests Python suite (this file pins the same contract).
//
// Tests the shipped `case "$STATE"` block in commands/steps/round-liveness.md: the block
// arms on an allow-list and must never arm on a misread of the subject. The block is run
// exactly as shipped, against the real claude-wrapper binary in an isolated state dir and
// vault, with only `--arm` intercepted so nothing is written by the arm itself.

const (
	roundLivenessStepPath = "../commands/steps/round-liveness.md"
	roundLivenessFull     = "Several Clusters and the Mac Write One Vault"
	roundLivenessArmed    = "ARM-CALLED"
	roundLivenessSession  = "11111111-2222-3333-4444-555555555555"
)

// shippedBlock returns the one ```bash block in the step that holds `case "$STATE"`.
func shippedBlock() string {
	text := readRepoFile(roundLivenessStepPath)
	re := regexp.MustCompile("(?s)```bash\n(.*?)```")
	var blocks []string
	for _, match := range re.FindAllStringSubmatch(text, -1) {
		if strings.Contains(match[1], `case "$STATE"`) {
			blocks = append(blocks, match[1])
		}
	}
	gomega.Expect(blocks).To(gomega.HaveLen(1),
		"expected one case block in %s, found %d", roundLivenessStepPath, len(blocks))
	return blocks[0]
}

type roundLivenessFixture struct {
	wrapper     string
	home        string
	stateDir    string
	vault       string
	plugin      string
	gateDir     string
	projectsDir string
}

func newRoundLivenessFixture() *roundLivenessFixture {
	tmp := ginkgo.GinkgoT().TempDir()
	fixture := &roundLivenessFixture{
		wrapper:     testClaudeWrapperBinary(),
		home:        filepath.Join(tmp, "home"),
		stateDir:    filepath.Join(tmp, "state"),
		vault:       filepath.Join(tmp, "vault"),
		plugin:      filepath.Join(tmp, "plugin"),
		gateDir:     filepath.Join(tmp, "gate"),
		projectsDir: filepath.Join(tmp, "projects"),
	}
	for _, dir := range []string{
		fixture.home, fixture.stateDir, filepath.Join(fixture.vault, "24 Goals"),
		fixture.plugin, fixture.gateDir, fixture.projectsDir,
	} {
		gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
	}
	page := filepath.Join(fixture.vault, "24 Goals", roundLivenessFull+".md")
	gomega.Expect(os.WriteFile(page, nil, 0o600)).To(gomega.Succeed())
	return fixture
}

// env is a minimal, fully isolated environment: HOME, the XDG state root and the
// answer-reach store are redirected under the fixture's temp dir, and
// CLAUDE_CODE_SESSION_ID is cleared so an `--arm` never emits a wrapper reach against
// the host daemon or writes a reach into the real user state.
func (f *roundLivenessFixture) env() []string {
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + f.home,
		"XDG_STATE_HOME=" + filepath.Join(f.home, ".local", "state"),
		"SUPERVISOR_ANSWER_REACH_DIR=" + filepath.Join(f.home, ".local", "state", "answer-reach"),
		"MANAGER_LIVENESS_STATE_DIR=" + f.stateDir,
		"MANAGER_GATE_LOOP_STATE_DIR=" + f.gateDir,
		"MANAGER_TRANSCRIPT_PROJECTS_DIR=" + f.projectsDir,
		"CLAUDE_CODE_SESSION_ID=",
	}
}

func (f *roundLivenessFixture) liveness(args ...string) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, f.wrapper, append([]string{"manager-liveness"}, args...)...)
	command.Env = f.env()
	out, err := command.CombinedOutput()
	gomega.Expect(err).NotTo(gomega.HaveOccurred(), "manager-liveness failed: %s", string(out))
}

// armOld arms, then moves the cadence back so it is past any limit.
func (f *roundLivenessFixture) armOld(age time.Duration) {
	f.liveness("--arm", "--subject", roundLivenessFull, "--branch", "goal", "--interval", "900")
	entries, err := os.ReadDir(f.stateDir)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	when := time.Now().Add(-age)
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".cadence") {
			path := filepath.Join(f.stateDir, entry.Name())
			gomega.Expect(os.Chtimes(path, when, when)).To(gomega.Succeed())
		}
	}
}

func (f *roundLivenessFixture) heartbeat(name string, age time.Duration) {
	dir := filepath.Join(f.gateDir, "vault")
	gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
	path := filepath.Join(dir, name)
	gomega.Expect(os.WriteFile(path, []byte("0 x rc=0\n"), 0o600)).To(gomega.Succeed())
	when := time.Now().Add(-age)
	gomega.Expect(os.Chtimes(path, when, when)).To(gomega.Succeed())
}

func (f *roundLivenessFixture) runBlock(subject, branch string) string {
	block := shippedBlock()
	replacer := strings.NewReplacer(
		"<subject>", subject,
		"<goal|topic>", branch,
		"<vault-root>", f.vault,
		"<clamped-seconds>", "900",
	)
	block = replacer.Replace(block)
	prelude := `claude-wrapper() { case " $* " in *" --arm "*) echo ` + roundLivenessArmed +
		` ;; *) "` + f.wrapper + `" "$@" ;; esac; }` + "\n"
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "bash", "-c", prelude+block)
	command.Env = append(f.env(), "CLAUDE_PLUGIN_ROOT="+f.plugin)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	gomega.Expect(err).NotTo(gomega.HaveOccurred(), "block failed: %s", stderr.String())
	return stdout.String()
}

func (f *roundLivenessFixture) state(subject, branch string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, f.wrapper, "manager-liveness", "--state",
		"--subject", subject, "--branch", branch, "--vault", f.vault)
	command.Env = f.env()
	out, err := command.Output()
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return strings.TrimSpace(strings.SplitN(string(out), "\t", 2)[0])
}

// roundLivenessSessionFiles writes the session id beside every cadence file and a fresh
// transcript for it, so `--state` reads WORKING/LAPSED rather than IDLE.
func (f *roundLivenessFixture) writeSessionFiles() {
	entries, err := os.ReadDir(f.stateDir)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".cadence") {
			stem := strings.TrimSuffix(entry.Name(), ".cadence")
			path := filepath.Join(f.stateDir, stem+".session")
			gomega.Expect(os.WriteFile(path, []byte(roundLivenessSession+"\n"), 0o600)).To(gomega.Succeed())
		}
	}
	proj := filepath.Join(f.projectsDir, "proj")
	gomega.Expect(os.MkdirAll(proj, 0o750)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(filepath.Join(proj, roundLivenessSession+".jsonl"),
		[]byte("{}\n"), 0o600)).To(gomega.Succeed())
}

var _ = ginkgo.Describe("commands/steps/round-liveness.md allow-list block", func() {
	ginkgo.It("never arms on an unresolvable subject", func() {
		f := newRoundLivenessFixture()
		f.liveness("--arm", "--subject", roundLivenessFull, "--branch", "goal", "--interval", "900")
		out := f.runBlock("Several Clusters", "goal")
		gomega.Expect(out).NotTo(gomega.ContainSubstring(roundLivenessArmed))
		gomega.Expect(out).To(gomega.ContainSubstring("refused"))
	})

	ginkgo.It("never arms on the wrong branch", func() {
		f := newRoundLivenessFixture()
		f.liveness("--arm", "--subject", roundLivenessFull, "--branch", "goal", "--interval", "900")
		f.liveness("--stop", "--subject", roundLivenessFull, "--branch", "goal")
		out := f.runBlock(roundLivenessFull, "topic")
		gomega.Expect(out).NotTo(gomega.ContainSubstring(roundLivenessArmed))
		gomega.Expect(out).To(gomega.ContainSubstring("WRONG-BRANCH"))
	})

	ginkgo.It("never arms a stopped subject", func() {
		f := newRoundLivenessFixture()
		f.liveness("--arm", "--subject", roundLivenessFull, "--branch", "goal", "--interval", "900")
		f.liveness("--stop", "--subject", roundLivenessFull, "--branch", "goal")
		// A stop is the page's `running: false` — the stop path writes no `.stopped` marker.
		page := filepath.Join(f.vault, "24 Goals", roundLivenessFull+".md")
		gomega.Expect(os.WriteFile(page, []byte("---\nrunning: false\n---\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(f.runBlock(roundLivenessFull, "goal")).NotTo(gomega.ContainSubstring(roundLivenessArmed))
	})

	ginkgo.It("never arms a sleeping subject", func() {
		f := newRoundLivenessFixture()
		f.liveness("--sleep", "--subject", roundLivenessFull, "--branch", "goal",
			"--until", "2999-01-01T00:00:00+00:00")
		gomega.Expect(f.runBlock(roundLivenessFull, "goal")).NotTo(gomega.ContainSubstring(roundLivenessArmed))
	})

	ginkgo.It("arms an OK subject", func() {
		f := newRoundLivenessFixture()
		f.liveness("--arm", "--subject", roundLivenessFull, "--branch", "goal", "--interval", "900")
		gomega.Expect(f.runBlock(roundLivenessFull, "goal")).To(gomega.ContainSubstring(roundLivenessArmed))
	})

	ginkgo.It("arms a never-armed subject whose page resolves", func() {
		f := newRoundLivenessFixture()
		gomega.Expect(f.runBlock(roundLivenessFull, "goal")).To(gomega.ContainSubstring(roundLivenessArmed))
	})

	ginkgo.It("arms an IDLE subject", func() {
		f := newRoundLivenessFixture()
		f.armOld(5000 * time.Second)
		base := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(
			strings.ToLower(roundLivenessFull), "-"), "-")
		f.heartbeat(base+".heartbeat", 5*time.Second)
		f.heartbeat("some-other-subject.heartbeat", 5*time.Second)
		gomega.Expect(f.state(roundLivenessFull, "goal")).To(gomega.Equal("IDLE"))
		gomega.Expect(f.runBlock(roundLivenessFull, "goal")).To(gomega.ContainSubstring(roundLivenessArmed))
	})

	ginkgo.It("arms a WORKING subject inside the cap", func() {
		f := newRoundLivenessFixture()
		f.armOld(2000 * time.Second)
		f.writeSessionFiles()
		gomega.Expect(f.state(roundLivenessFull, "goal")).To(gomega.Equal("WORKING"))
		gomega.Expect(f.runBlock(roundLivenessFull, "goal")).To(gomega.ContainSubstring(roundLivenessArmed))
	})

	ginkgo.It("arms a LAPSED subject past the hard cap", func() {
		f := newRoundLivenessFixture()
		f.armOld(5000 * time.Second)
		f.writeSessionFiles()
		gomega.Expect(f.state(roundLivenessFull, "goal")).To(gomega.Equal("LAPSED"))
		gomega.Expect(f.runBlock(roundLivenessFull, "goal")).To(gomega.ContainSubstring(roundLivenessArmed))
	})

	ginkgo.It("keeps the fallback branch non-arming", func() {
		block := shippedBlock()
		var fallback []string
		for _, line := range strings.Split(block, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "*)") {
				fallback = append(fallback, line)
			}
		}
		gomega.Expect(fallback).To(gomega.HaveLen(1), block)
		gomega.Expect(fallback[0]).NotTo(gomega.ContainSubstring("--arm"))
	})
})
