// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	stderrors "errors"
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
// `cases.json` records the capture SHA; the capture harness lives in a follow-up PR.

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

	ginkgo.It("takes the client's row over a disagreeing page on disk", func() {
		root := ginkgo.GinkgoT().TempDir()
		vault := filepath.Join(root, "vault")
		tasksDir := filepath.Join(vault, "25 Tasks")
		gomega.Expect(os.MkdirAll(tasksDir, 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(tasksDir, "A Row.md"),
			[]byte("---\nclaude_session_id: disk-sid\napproved_at: 2026-11-06T00:00:00Z\nstatus: in_progress\n---\n"),
			0o600)).To(gomega.Succeed())
		projects := filepath.Join(root, "projects")
		gomega.Expect(os.MkdirAll(filepath.Join(projects, "-Users-someone-vault"), 0o750)).To(gomega.Succeed())
		writeDecisionParkTranscript(projects, "client-sid", "2026-11-01T00:00:00Z")
		decider := &DecisionParkDecider{
			VaultPath: vault,
			Vault:     "vault",
			Rows: decisionParkFakeRows{rows: []VaultAPIRow{{
				Title: "A Row", Status: "in_progress", SessionID: "client-sid",
				ApprovedAt: "2026-11-06T00:00:00Z",
			}}},
			TranscriptDir: projects,
			Now:           func() time.Time { return time.Unix(1800000000, 0) },
			Session: func(context.Context, string) (string, error) {
				return "ABSENT", nil
			},
		}
		readings := decider.Decide(context.Background())
		gomega.Expect(readings.OK).To(gomega.BeTrue())
		gomega.Expect(readings.Rows).To(gomega.HaveLen(1))
		gomega.Expect(readings.Rows[0].SessionID).To(gomega.Equal("client-sid"))
	})

	// One cleared approval and one absent session: only the status decides.
	ginkgo.DescribeTable("offers a resume only for an unfinished task",
		func(status string, candidates int) {
			projects := ginkgo.GinkgoT().TempDir()
			gomega.Expect(os.MkdirAll(filepath.Join(projects, "-Users-someone-vault"), 0o750)).To(gomega.Succeed())
			writeDecisionParkTranscript(projects, "sid-1", "2026-11-01T00:00:00Z")
			decider := &DecisionParkDecider{
				VaultPath: ginkgo.GinkgoT().TempDir(),
				Vault:     "vault",
				Rows: decisionParkFakeRows{rows: []VaultAPIRow{{
					Title: "A Row", Status: status, SessionID: "sid-1",
					ApprovedAt: "2026-11-06T00:00:00Z",
				}}},
				ResumesDir:    ginkgo.GinkgoT().TempDir(),
				TranscriptDir: projects,
				Now:           func() time.Time { return time.Unix(1800000000, 0) },
				Session: func(context.Context, string) (string, error) {
					return "ABSENT", nil
				},
			}

			readings := decider.Decide(context.Background())

			gomega.Expect(readings.OK).To(gomega.BeTrue())
			gomega.Expect(readings.Candidates).To(gomega.Equal(candidates))
			gomega.Expect(readings.Rows).To(gomega.HaveLen(candidates))
		},
		ginkgo.Entry("completed", "completed", 0),
		ginkgo.Entry("aborted", "aborted", 0),
		ginkgo.Entry("in_progress", "in_progress", 1),
	)

	ginkgo.It("reports a vault-api outage as not ok, never an empty result", func() {
		decider := &DecisionParkDecider{
			VaultPath: ginkgo.GinkgoT().TempDir(),
			Vault:     "vault",
			Rows:      decisionParkFakeRows{err: stderrors.New("vault-api down")},
		}
		readings := decider.Decide(context.Background())
		gomega.Expect(readings.OK).To(gomega.BeFalse())
		gomega.Expect(readings.Reason).To(gomega.ContainSubstring("task rows unreadable"))
		gomega.Expect(readings.Rows).To(gomega.BeEmpty())
	})

	ginkgo.It("answers an empty vault as no candidates, not an error", func() {
		decider := &DecisionParkDecider{
			VaultPath: ginkgo.GinkgoT().TempDir(),
			Vault:     "vault",
			Rows:      decisionParkFakeRows{},
		}
		readings := decider.Decide(context.Background())
		gomega.Expect(readings.OK).To(gomega.BeTrue())
		gomega.Expect(readings.Candidates).To(gomega.Equal(0))
		gomega.Expect(readings.Rows).To(gomega.BeEmpty())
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

// decisionParkFakeRows serves fixed typed task rows for the decider.
type decisionParkFakeRows struct {
	rows []VaultAPIRow
	err  error
}

func (f decisionParkFakeRows) ListVault(context.Context, string, string) ([]VaultAPIRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

func (f decisionParkFakeRows) Page(context.Context, string, string, string) (VaultAPIPage, error) {
	return VaultAPIPage{}, nil
}

// decisionParkRowFromFixture projects one captured fixture page's frontmatter
// onto the typed row vault-api serves, test-side only.
func decisionParkRowFromFixture(name string, fm map[string]string) VaultAPIRow {
	row := VaultAPIRow{Title: name, Path: "25 Tasks/" + name + ".md"}
	for key, value := range fm {
		switch key {
		case "status":
			row.Status = value
		case "claude_session_id":
			row.SessionID = value
		case "approved_at":
			row.ApprovedAt = value
		case "reapproved_at":
			row.ReapprovedAt = value
		case "completed_date":
			row.CompletedDate = value
		case "blocked_by":
			row.BlockedBy = []string{value}
		}
	}
	return row
}

// replayDecisionPark builds a temp vault from one captured case and runs the Go
// decider over the fixture's typed rows.
func replayDecisionPark(c decisionParkCase, now float64) DecisionParkReadings {
	root := ginkgo.GinkgoT().TempDir()
	vault := filepath.Join(root, "vault")
	projects := filepath.Join(root, "projects")
	store := filepath.Join(root, "store")
	for _, dir := range []string{filepath.Join(projects, "-Users-someone-vault"), store} {
		gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
	}
	rows := make([]VaultAPIRow, 0, len(c.Case.Tasks)+len(c.Case.Deps))
	for name, fm := range c.Case.Tasks {
		rows = append(rows, decisionParkRowFromFixture(name, fm))
	}
	for name, fm := range c.Case.Deps {
		rows = append(rows, decisionParkRowFromFixture(name, fm))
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
	var rowSource VaultScopedTaskLister = decisionParkFakeRows{rows: rows}
	if c.Case.MissingTasksDir {
		rowSource = decisionParkFakeRows{err: stderrors.New("vault-api down")}
	}
	verdicts := c.Case.Verdicts
	decider := &DecisionParkDecider{
		VaultPath:     vault,
		Vault:         "vault",
		Rows:          rowSource,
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

func writeDecisionParkTranscript(projects, sid, last string) {
	body := `{"type": "user", "timestamp": "2026-11-01T00:00:00Z"}` + "\n" +
		`{"type": "assistant", "timestamp": "` + last + `"}` + "\n"
	gomega.Expect(os.WriteFile(filepath.Join(projects, "-Users-someone-vault", sid+".jsonl"), []byte(body), 0o600)).To(gomega.Succeed())
}

var _ = ginkgo.Describe("DecisionParkDecider transcript index", func() {
	ginkgo.It("lists every non-dot project dir once and finds a session across them", func() {
		projects := ginkgo.GinkgoT().TempDir()
		for _, dir := range []string{"-project-a", "-project-b", ".hidden"} {
			gomega.Expect(os.MkdirAll(filepath.Join(projects, dir), 0o750)).To(gomega.Succeed())
		}
		write := func(dir, sid, last string) {
			body := `{"type":"assistant","timestamp":"` + last + `"}` + "\n"
			gomega.Expect(os.WriteFile(
				filepath.Join(projects, dir, sid+".jsonl"), []byte(body), 0o600,
			)).To(gomega.Succeed())
		}
		write("-project-a", "sid-1", "2026-11-01T00:00:00Z")
		write("-project-b", "sid-1", "2026-11-01T00:01:00Z")
		write(".hidden", "sid-2", "2026-11-01T00:00:00Z")

		decider := &DecisionParkDecider{TranscriptDir: projects}
		index := decider.transcriptIndex()

		// Same order filepath.Glob returns: project dirs in lexical order.
		gomega.Expect(index["sid-1"]).To(gomega.Equal([]string{
			filepath.Join(projects, "-project-a", "sid-1.jsonl"),
			filepath.Join(projects, "-project-b", "sid-1.jsonl"),
		}))
		gomega.Expect(index).NotTo(gomega.HaveKey("sid-2"), "dot dirs are skipped like Glob's *")

		turn, ok := decider.lastTurn(context.Background(), "sid-1", index)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(turn.UTC().Format(time.RFC3339)).To(gomega.Equal("2026-11-01T00:00:00Z"))
	})
})
