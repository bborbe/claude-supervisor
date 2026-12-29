// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerpredispatch"
)

// bucketFixture is one scratch vault plus isolated manager-predispatch and
// sweep-gate state for a bucket-writer spec.
type bucketFixture struct {
	root       string
	vault      string
	stateDir   string
	sweepState string
}

const bucketRunbook = "# Manager Session (fixture)\n\n" +
	"**Step 4 — Classify into the full bucket set** — **this is the canonical set; there is no second one.** " +
	"(progressing / stuck / waiting-on-human / waiting-approval / parked-on-unregistered-gate / " +
	"waiting-external / waiting-declared / done / ready-to-start / blocked-upstream / close-me / orphaned)\n\n" +
	"- **Non-bucket dispositions — `hold`, `backlog` and `👤 YOURS`.** These are not among the canonical set.\n"

func newBucketFixture() *bucketFixture {
	root := GinkgoT().TempDir()
	fixture := &bucketFixture{
		root:       root,
		vault:      filepath.Join(root, "vault"),
		stateDir:   filepath.Join(root, "state"),
		sweepState: filepath.Join(root, "sweep-gate"),
	}
	for _, dir := range []string{
		filepath.Join(fixture.vault, "24 Goals"),
		filepath.Join(fixture.vault, "23 Topics"),
		filepath.Join(fixture.vault, "25 Tasks"),
		filepath.Join(fixture.vault, "65 Runbooks"),
		fixture.stateDir,
		fixture.sweepState,
	} {
		Expect(os.MkdirAll(dir, 0o755)).To(Succeed())
	}
	Expect(os.WriteFile(
		filepath.Join(fixture.vault, "65 Runbooks", "Manager Session.md"),
		[]byte(bucketRunbook), 0o644)).To(Succeed())
	Expect(os.WriteFile(
		filepath.Join(fixture.vault, "24 Goals", "Goal One.md"),
		[]byte("---\npage_type: goal\nstatus: in_progress\nphase: execution\n---\n\n# Tasks\n"), 0o644)).
		To(Succeed())
	fixture.setEnv()
	restoreVaultAPI := wireDiskVaultAPI(root)
	DeferCleanup(restoreVaultAPI)
	return fixture
}

func (f *bucketFixture) setEnv() {
	env := map[string]string{
		"MANAGER_PREDISPATCH_STATE_DIR": f.stateDir,
		"SWEEP_GATE_STATE_DIR":          f.sweepState,
		"SWEEP_GATE_SETTLED_DIR":        filepath.Join(f.root, "settled"),
		"SWEEP_GATE_FEED_DIR":           filepath.Join(f.root, "feed"),
		"SWEEP_GATE_HOLDS":              filepath.Join(f.root, "session-holds.json"),
		"SWEEP_GATE_WORKER_MANAGER_DIR": filepath.Join(f.root, "worker-manager"),
		"SWEEP_GATE_TOOL_MARKER_DIR":    filepath.Join(f.root, "tool-markers"),
		"SWEEP_GATE_TRANSCRIPT_DIR":     filepath.Join(f.root, "transcripts"),
		"SWEEP_GATE_HEARTBEAT_DIR":      filepath.Join(f.root, "heartbeat"),
		"SWEEP_GATE_STORE_URL":          "http://127.0.0.1:1",
		"SWEEP_GATE_BASE":               filepath.Join(f.root, "loop-snapshots"),
	}
	for key, value := range env {
		previous, had := os.LookupEnv(key)
		Expect(os.Setenv(key, value)).To(Succeed())
		DeferCleanup(func() {
			if had {
				_ = os.Setenv(key, previous)
			} else {
				_ = os.Unsetenv(key)
			}
		})
	}
}

func (f *bucketFixture) writeTask(name, frontmatter string) {
	path := filepath.Join(f.vault, "25 Tasks", name+".md")
	content := "---\n" + frontmatter + "---\nTags: [[Task]]\n\n---\n\nBody.\n"
	Expect(os.WriteFile(path, []byte(content), 0o644)).To(Succeed())
}

func (f *bucketFixture) writeTracked(names ...string) {
	path := filepath.Join(f.stateDir, "goal-one.tracked.txt")
	Expect(os.WriteFile(path, []byte(strings.Join(names, "\n")+"\n"), 0o644)).To(Succeed())
}

func (f *bucketFixture) run(args ...string) (int, string, string) {
	return f.runWithStdin(`{"progressing":["Typed Name"],"done":[]}`, args...)
}

func (f *bucketFixture) runWithStdin(stdin string, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	exit := managerpredispatch.Run(
		context.Background(),
		append([]string{"--vault", f.vault, "--subject", "Goal One"}, args...),
		strings.NewReader(stdin),
		&stdout, &stderr)
	return exit, stdout.String(), stderr.String()
}

func (f *bucketFixture) bucketsPath() string {
	return filepath.Join(f.stateDir, "goal-one.buckets.json")
}

func (f *bucketFixture) classifierRowsPath() string {
	return filepath.Join(f.stateDir, "goal-one.classifier-rows.json")
}

func readBucketSets(path string) map[string][]string {
	raw, err := os.ReadFile(path)
	Expect(err).NotTo(HaveOccurred())
	var sets map[string][]string
	Expect(json.Unmarshal(raw, &sets)).To(Succeed())
	return sets
}

var _ = Describe("manager-predispatch --write-buckets", func() {
	It("writes the Go classifier's classification and ignores a typed list on stdin", func() {
		f := newBucketFixture()
		f.writeTask("Alpha Task", "status: next\nphase: planning\ngoals:\n    - '[[Goal One]]'\n")
		f.writeTask("Beta Task", "status: completed\nphase: done\ngoals:\n    - '[[Goal One]]'\n")
		f.writeTask("Gamma Task",
			"status: in_progress\nphase: execution\nclaude_session_id: dead-session-0001\ngoals:\n    - '[[Goal One]]'\n")
		f.writeTask("Delta Task", "status: in_progress\nphase: todo\ngoals:\n    - '[[Goal One]]'\n")
		f.writeTask("Epsilon Task", "status: hold\ngoals:\n    - '[[Goal One]]'\n")
		f.writeTracked("Alpha Task", "Beta Task", "Gamma Task", "Delta Task", "Epsilon Task")

		exit, stdout, stderr := f.run("--write-buckets")
		Expect(exit).To(Equal(0), stderr)
		Expect(stdout).To(Equal(f.bucketsPath() + "\n"))
		Expect(stderr).NotTo(ContainSubstring("Typed Name"))

		sets := readBucketSets(f.bucketsPath())
		Expect(sets["ready-to-start"]).To(Equal([]string{"Alpha Task"}))
		Expect(sets["done"]).To(Equal([]string{"Beta Task"}))
		Expect(sets["orphaned"]).To(Equal([]string{"Gamma Task"}))
		Expect(sets["waiting-approval"]).To(Equal([]string{"Delta Task"}))
		Expect(sets["hold"]).To(Equal([]string{"Epsilon Task"}))
		Expect(sets["close-me"]).To(BeEmpty())
		for _, names := range sets {
			Expect(names).NotTo(ContainElement("Typed Name"))
		}

		raw, err := os.ReadFile(f.classifierRowsPath())
		Expect(err).NotTo(HaveOccurred())
		var artifact struct {
			Subject      string `json:"subject"`
			Vault        string `json:"vault"`
			ClassifiedAt string `json:"classified_at"`
			Rows         []struct {
				Name   string `json:"name"`
				Bucket string `json:"bucket"`
			} `json:"rows"`
		}
		Expect(json.Unmarshal(raw, &artifact)).To(Succeed())
		Expect(artifact.Subject).To(Equal("Goal One"))
		Expect(artifact.Vault).To(Equal(f.vault))
		Expect(artifact.ClassifiedAt).NotTo(BeEmpty())
		Expect(artifact.Rows).To(HaveLen(5))
		byName := map[string]string{}
		for _, row := range artifact.Rows {
			byName[row.Name] = row.Bucket
		}
		Expect(byName["Alpha Task"]).To(Equal("ready"))
		Expect(byName["Beta Task"]).To(Equal("done"))
		Expect(byName["Gamma Task"]).To(Equal("orphaned"))
	})

	It("refuses a classifier key with no runbook name, leaving the previous bucket file unchanged", func() {
		f := newBucketFixture()
		f.writeTask("Alpha Task", "status: next\nphase: planning\ngoals:\n    - '[[Goal One]]'\n")
		f.writeTask("Odd Task", "status: mystery\ngoals:\n    - '[[Goal One]]'\n")
		f.writeTracked("Alpha Task", "Odd Task")
		Expect(os.WriteFile(f.bucketsPath(), []byte("{\"sentinel\":[]}\n"), 0o644)).To(Succeed())

		exit, _, stderr := f.run("--write-buckets")
		Expect(exit).To(Equal(2))
		Expect(stderr).To(ContainSubstring("Odd Task"))
		Expect(stderr).To(ContainSubstring("other"))
		Expect(stderr).To(ContainSubstring("nothing written"))
		Expect(os.ReadFile(f.bucketsPath())).To(Equal([]byte("{\"sentinel\":[]}\n")))
		Expect(f.classifierRowsPath()).NotTo(BeAnExistingFile())
	})

	It("refuses an empty classifier result and writes nothing", func() {
		f := newBucketFixture()
		f.writeTracked() // empty tracked set; the goal has no tasks either

		exit, _, stderr := f.run("--write-buckets")
		Expect(exit).To(Equal(2))
		Expect(stderr).To(ContainSubstring("no rows"))
		Expect(f.bucketsPath()).NotTo(BeAnExistingFile())
		Expect(f.classifierRowsPath()).NotTo(BeAnExistingFile())
	})

	It("refuses when the classifier rows are not the staged tracked set", func() {
		f := newBucketFixture()
		f.writeTask("Alpha Task", "status: next\nphase: planning\ngoals:\n    - '[[Goal One]]'\n")
		f.writeTracked("Alpha Task", "Ghost Task")

		exit, _, stderr := f.run("--write-buckets")
		Expect(exit).To(Equal(2))
		Expect(stderr).To(ContainSubstring("Ghost Task"))
		Expect(stderr).To(ContainSubstring("tracked set"))
		Expect(f.bucketsPath()).NotTo(BeAnExistingFile())
	})

	It("never reads a stale cached rows file — the classifier runs on demand", func() {
		f := newBucketFixture()
		f.writeTask("Alpha Task", "status: next\nphase: planning\ngoals:\n    - '[[Goal One]]'\n")
		f.writeTracked("Alpha Task")
		familyDir := filepath.Join(f.sweepState, "vaults", "vault")
		Expect(os.MkdirAll(familyDir, 0o755)).To(Succeed())
		staleRows := filepath.Join(familyDir, "goal-one.rows.json")
		Expect(os.WriteFile(staleRows,
			[]byte(`[{"name":"Typed Name","bucket":"done"}]`), 0o644)).To(Succeed())
		old := time.Now().Add(-2 * time.Hour)
		Expect(os.Chtimes(staleRows, old, old)).To(Succeed())

		exit, _, stderr := f.run("--write-buckets")
		Expect(exit).To(Equal(0), stderr)
		Expect(stderr).To(ContainSubstring("refusing stale cached rows"))
		sets := readBucketSets(f.bucketsPath())
		Expect(sets["ready-to-start"]).To(Equal([]string{"Alpha Task"}))
		Expect(sets["done"]).To(BeEmpty())
	})

	It("refuses stale staged bucket sets at --save, leaving the store unchanged", func() {
		f := newBucketFixture()
		f.writeTask("Alpha Task", "status: next\nphase: planning\ngoals:\n    - '[[Goal One]]'\n")
		f.writeTracked("Alpha Task")
		Expect(os.WriteFile(
			filepath.Join(f.stateDir, "goal-one.table"),
			[]byte("Alpha Task\n"), 0o644)).To(Succeed())
		classifierPath := f.classifierRowsPath()
		Expect(os.WriteFile(classifierPath, []byte(`{"rows":[]}`), 0o644)).To(Succeed())
		old := time.Now().Add(-2 * time.Hour)
		Expect(os.Chtimes(classifierPath, old, old)).To(Succeed())
		Expect(os.WriteFile(f.bucketsPath(),
			[]byte("{\"done\":[\"Alpha Task\"]}"), 0o644)).To(Succeed())
		Expect(os.Chtimes(f.bucketsPath(), old, old)).To(Succeed())

		exit, _, stderr := f.runWithStdin("", "--save")
		Expect(exit).To(Equal(2))
		Expect(stderr).To(ContainSubstring("refusing stale bucket sets"))
		Expect(filepath.Join(f.stateDir, "goal-one.json")).NotTo(BeAnExistingFile())
	})
})
