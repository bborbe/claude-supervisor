// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// These specs replay the fixture set captured from `scripts/decision-park-resume.py`
// (testdata/decisionpark/cases.json) through the Go decider and assert identical
// records. The oracle is the Python's own output, captured before the script was
// deleted — not the Go's own output, which could only ever agree with itself.
//
// Regenerating: `python3 testdata/decisionpark/capture.py` with the Python present.

// decisionParkCase is one captured case: its inputs and the Python's expected output.
type decisionParkCase struct {
	Name string `json:"name"`
	Case struct {
		Tasks           map[string]map[string]string `json:"tasks"`
		Deps            map[string]map[string]string `json:"deps"`
		Transcripts     map[string]string            `json:"transcripts"`
		Verdicts        map[string]string            `json:"verdicts"`
		Store           map[string][]float64         `json:"store"`
		MissingTasksDir bool                         `json:"missing_tasks_dir"`
	} `json:"case"`
	Exit   int                  `json:"exit"`
	Expect DecisionParkReadings `json:"expect"`
}

// decisionParkFixture is the captured file.
type decisionParkFixture struct {
	Now   float64            `json:"now"`
	Cases []decisionParkCase `json:"cases"`
}

var _ = ginkgo.Describe("DecisionParkDecider", func() {
	var cases decisionParkFixture
	ginkgo.BeforeEach(func() {
		raw, err := os.ReadFile(filepath.Join("..", "testdata", "decisionpark", "cases.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(json.Unmarshal(raw, &cases)).To(gomega.Succeed())
		gomega.Expect(cases.Cases).NotTo(gomega.BeEmpty())
	})

	ginkgo.It("replays every captured Python case with identical records", func() {
		for _, c := range cases.Cases {
			readings := replayDecisionPark(c, cases.Now)
			gomega.Expect(readings.OK).To(gomega.Equal(c.Expect.OK), c.Name)
			if !c.Expect.OK {
				gomega.Expect(readings.Reason).NotTo(gomega.BeEmpty(), c.Name)
				continue
			}
			gomega.Expect(readings.Candidates).To(gomega.Equal(c.Expect.Candidates), c.Name)
			gomega.Expect(readings.Rows).To(gomega.Equal(c.Expect.Rows), c.Name)
			gomega.Expect(readings.Unread).To(gomega.Equal(c.Expect.Unread), c.Name)
		}
	})

	ginkgo.It("derives the .decision path from the digest stem and refuses a non-digest", func() {
		ctx := context.Background()
		path, err := DecisionParkDecisionPath(ctx, "/state/handback/2026-11-13T00-15Z.digest")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(path).To(gomega.Equal("/state/handback/2026-11-13T00-15Z.decision"))

		_, err = DecisionParkDecisionPath(ctx, "/state/handback/round.drive")
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("persists the readings beside the digest with the same line it prints", func() {
		ctx := context.Background()
		dir := ginkgo.GinkgoT().TempDir()
		digest := filepath.Join(dir, "2026-11-13T00-15Z.digest")
		readings := DecisionParkReadings{
			OK:         true,
			Candidates: 2,
			Rows: []DecisionParkRow{
				{Task: "Approved Row", SessionID: "sid-a", Verdict: "resume", Kind: "a", Detail: "attempt 1 of 3"},
				{Task: "Blocked Row", SessionID: "sid-d", Verdict: "resume", Kind: "d", Detail: "attempt 1 of 3"},
			},
			Unread: []DecisionParkUnread{},
		}
		path, err := PersistDecisionPark(ctx, digest, readings, time.Unix(1_800_000_000, 0))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		raw, err := os.ReadFile(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
		gomega.Expect(lines[0]).To(gomega.Equal("round=2026-11-13T00-15Z"))
		gomega.Expect(lines[2]).To(gomega.Equal("status=ok"))
		gomega.Expect(lines[3]).To(gomega.Equal(
			"decision-candidates=2 · decision-resumed-a=1 · decision-resumed-d=1 · decision-unread=0"))
	})
})

// replayDecisionPark builds a temp vault from one captured case and runs the Go
// decider over it.
func replayDecisionPark(c decisionParkCase, now float64) DecisionParkReadings {
	root := ginkgo.GinkgoT().TempDir()
	vault := filepath.Join(root, "vault")
	tasks := filepath.Join(vault, "25 Tasks")
	projects := filepath.Join(root, "projects")
	store := filepath.Join(root, "store")
	for _, dir := range []string{tasks, filepath.Join(projects, "-Users-someone-vault"), store} {
		gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
	}
	for name, fm := range c.Case.Tasks {
		writeDecisionParkTask(tasks, name, fm)
	}
	for name, fm := range c.Case.Deps {
		writeDecisionParkTask(tasks, name, fm)
	}
	for sid, last := range c.Case.Transcripts {
		writeDecisionParkTranscript(projects, sid, last)
	}
	ctx := context.Background()
	for name, stamps := range c.Case.Store {
		for _, stamp := range stamps {
			seed := NewTopicKeepaliveStore(vault, name, "decision-park")
			seed.ResumesDir = store
			seed.Now = func() time.Time { return time.Unix(int64(stamp), 0) }
			gomega.Expect(seed.RecordResume(ctx, "sid-1")).To(gomega.Succeed())
		}
	}
	tasksDir := tasks
	if c.Case.MissingTasksDir {
		tasksDir = filepath.Join(root, "nope")
	}
	verdicts := c.Case.Verdicts
	decider := &DecisionParkDecider{
		VaultPath:     vault,
		TasksDir:      tasksDir,
		ResumesDir:    store,
		TranscriptDir: projects,
		Now:           func() time.Time { return time.Unix(int64(now), 0) },
		Session: func(_ context.Context, sid string) (string, error) {
			if verdict, ok := verdicts[sid]; ok {
				return verdict, nil
			}
			return "ABSENT", nil
		},
	}
	return decider.Decide(ctx)
}

func writeDecisionParkTask(dir, name string, fm map[string]string) {
	var builder strings.Builder
	builder.WriteString("---\n")
	for key, value := range fm {
		builder.WriteString(key + ": " + value + "\n")
	}
	builder.WriteString("---\n\n# Impact\n")
	gomega.Expect(os.WriteFile(filepath.Join(dir, name+".md"), []byte(builder.String()), 0o600)).To(gomega.Succeed())
}

func writeDecisionParkTranscript(projects, sid, last string) {
	body := `{"type": "user", "timestamp": "2026-11-01T00:00:00Z"}` + "\n" +
		`{"type": "assistant", "timestamp": "` + last + `"}` + "\n"
	gomega.Expect(os.WriteFile(filepath.Join(projects, "-Users-someone-vault", sid+".jsonl"), []byte(body), 0o600)).To(gomega.Succeed())
}
