// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package progresswindow_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/progresswindow"
)

// fakeProgressVaultAPI answers the task projection the anchor-goals lookup reads.
type fakeProgressVaultAPI struct {
	rows []pkg.VaultAPIRow
	err  error
}

func (f *fakeProgressVaultAPI) List(context.Context, string) ([]pkg.VaultAPIRow, error) {
	return nil, nil
}

func (f *fakeProgressVaultAPI) ListAll(context.Context, string) ([]pkg.VaultAPIRow, error) {
	return nil, nil
}

func (f *fakeProgressVaultAPI) ListFields(
	_ context.Context,
	kind string,
	_ []string,
) ([]pkg.VaultAPIRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	if kind != "task" {
		return nil, nil
	}
	return f.rows, nil
}

func (f *fakeProgressVaultAPI) ListRunning(context.Context, string) ([]pkg.VaultAPIRow, error) {
	return nil, nil
}

func (f *fakeProgressVaultAPI) Page(
	context.Context,
	string,
	string,
	string,
) (pkg.VaultAPIPage, error) {
	return pkg.VaultAPIPage{}, nil
}

type world struct {
	root, projects, sessions, state, vault, anchor, sid string
	now, since, until                                   time.Time
}

func newWorld() *world {
	root := ginkgo.GinkgoT().TempDir()
	now := time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC)
	w := &world{
		root: root, projects: filepath.Join(root, "projects"), sessions: filepath.Join(root, "sessions"),
		state: filepath.Join(root, "state"), sid: "11111111-2222-3333-4444-555555555555",
		now: now, until: now, since: time.Date(2026, 10, 18, 11, 45, 0, 0, time.UTC),
	}
	gomega.Expect(os.MkdirAll(filepath.Join(w.projects, "proj"), 0o755)).To(gomega.Succeed())
	gomega.Expect(os.MkdirAll(w.sessions, 0o755)).To(gomega.Succeed())
	gomega.Expect(os.MkdirAll(w.state, 0o755)).To(gomega.Succeed())
	w.vault = initRepo()
	gomega.Expect(os.MkdirAll(filepath.Join(w.vault, "25 Tasks"), 0o755)).To(gomega.Succeed())
	gomega.Expect(os.MkdirAll(filepath.Join(w.vault, "24 Goals"), 0o755)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(filepath.Join(w.vault, "24 Goals", "The Goal.md"),
		[]byte("# Tasks\n\n- [ ] [[T]] — closes SC2: worker tier\n"), 0o644)).To(gomega.Succeed())
	w.anchor = filepath.Join(w.vault, "25 Tasks", "T.md")
	gomega.Expect(os.WriteFile(filepath.Join(w.sessions, "4242.json"),
		[]byte(`{"pid":4242,"sessionId":"`+w.sid+`","status":"busy","startedAt":1760781600000}`), 0o644)).To(gomega.Succeed())
	text := anchorText(
		[]string{"[ ] SC1: first criterion", "[ ] SC2: second criterion"},
		[]string{"[ ] make precommit green"}, nil, nil, []string{"- [ ] do the work"})
	gomega.Expect(os.WriteFile(w.anchor, []byte(text), 0o644)).To(gomega.Succeed())
	gitRun(w.vault, nil, "add", "--", "25 Tasks/T.md", "24 Goals/The Goal.md")
	gitRun(w.vault, timePtr(w.since.Add(-100*time.Minute)), "commit", "-q", "-m", "initial")
	ginkgo.GinkgoT().Setenv("SUPERVISOR_PROJECTS_DIR", w.projects)
	ginkgo.GinkgoT().Setenv("SUPERVISOR_SESSIONS_DIR", w.sessions)
	ginkgo.GinkgoT().Setenv("SUPERVISOR_STATE_DIR", w.state)
	ginkgo.GinkgoT().Setenv("OBSIDIAN_ROOT", root)
	ginkgo.GinkgoT().Setenv("CLAUDE_WRAPPER_BIN", filepath.Join(root, "missing-wrapper"))
	return w
}
func timePtr(value time.Time) *time.Time { return &value }
func (w *world) writeTranscript(lines ...string) {
	gomega.Expect(os.WriteFile(filepath.Join(w.projects, "proj", w.sid+".jsonl"),
		[]byte(strings.Join(lines, "\n")+"\n"), 0o644)).To(gomega.Succeed())
}
func (w *world) tickAt(when time.Time, text string) {
	gomega.Expect(os.WriteFile(w.anchor, []byte(text), 0o644)).To(gomega.Succeed())
	gitRun(w.vault, nil, "add", "--", "25 Tasks/T.md")
	gitRun(w.vault, &when, "commit", "-q", "-m", "tick")
}

var _ = ginkgo.Describe("progress-window measure and CLI", func() {
	ginkgo.It("reports a tick as PROGRESSING and renders the block", func() {
		w := newWorld()
		w.writeTranscript(`{"type":"user","timestamp":"2026-10-18T10:00:00Z","message":{"role":"user","content":"start"}}`)
		ticked := anchorText([]string{"[x] SC1: first criterion", "[ ] SC2: second criterion"},
			[]string{"[ ] make precommit green"}, nil, nil, []string{"- [ ] do the work"})
		w.tickAt(w.since.Add(5*time.Minute), ticked)
		report, err := progresswindow.Measure(progresswindow.Options{
			Session: w.sid, Anchor: w.anchor, Since: progresswindow.ISO(w.since),
			Until: progresswindow.ISO(w.until), Now: progresswindow.ISO(w.now), JSON: true,
			VaultAPI: &fakeProgressVaultAPI{rows: []pkg.VaultAPIRow{
				{Vault: filepath.Base(w.vault), Path: "25 Tasks/T.md", Goals: []string{"[[The Goal]]"}},
			}},
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(report.Verdict).To(gomega.Equal("PROGRESSING"))
		gomega.Expect(report.Boxes.Open).To(gomega.Equal([]string{"SC2", "DoD1"}))
		gomega.Expect(report.Toward).To(gomega.ContainElement("Task SC1 → Goal SC2"))
		for _, field := range []string{"⏱ Window", "Moved:", "Toward:", "Subject:", "Activity:"} {
			gomega.Expect(report.Block).To(gomega.ContainSubstring(field))
		}
	})
	ginkgo.It("takes the anchor goals from the vault-api row over a disagreeing page on disk", func() {
		w := newWorld()
		w.writeTranscript(`{"type":"user","timestamp":"2026-10-18T10:00:00Z","message":{"role":"user","content":"start"}}`)
		ticked := strings.Replace(anchorText([]string{"[x] SC1: first criterion", "[ ] SC2: second criterion"},
			[]string{"[ ] make precommit green"}, nil, nil, []string{"- [ ] do the work"}),
			"[[The Goal]]", "[[Other Goal]]", 1)
		w.tickAt(w.since.Add(5*time.Minute), ticked)
		report, err := progresswindow.Measure(progresswindow.Options{
			Session: w.sid, Anchor: w.anchor, Since: progresswindow.ISO(w.since),
			Until: progresswindow.ISO(w.until), Now: progresswindow.ISO(w.now), JSON: true,
			VaultAPI: &fakeProgressVaultAPI{rows: []pkg.VaultAPIRow{
				{Vault: filepath.Base(w.vault), Path: "25 Tasks/T.md", Goals: []string{"[[The Goal]]"}},
			}},
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(report.Toward).To(gomega.ContainElement("Task SC1 → Goal SC2"))
	})
	ginkgo.It("drops the goal links on a vault-api outage instead of falling back to disk", func() {
		w := newWorld()
		w.writeTranscript(`{"type":"user","timestamp":"2026-10-18T10:00:00Z","message":{"role":"user","content":"start"}}`)
		ticked := anchorText([]string{"[x] SC1: first criterion", "[ ] SC2: second criterion"},
			[]string{"[ ] make precommit green"}, nil, nil, []string{"- [ ] do the work"})
		w.tickAt(w.since.Add(5*time.Minute), ticked)
		report, err := progresswindow.Measure(progresswindow.Options{
			Session: w.sid, Anchor: w.anchor, Since: progresswindow.ISO(w.since),
			Until: progresswindow.ISO(w.until), Now: progresswindow.ISO(w.now), JSON: true,
			VaultAPI: &fakeProgressVaultAPI{err: pkg.ErrVaultAPIUnavailable},
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(report.Toward).NotTo(gomega.ContainElement("Task SC1 → Goal SC2"))
	})
	ginkgo.It("drops the goal links when no row matches the anchor", func() {
		w := newWorld()
		w.writeTranscript(`{"type":"user","timestamp":"2026-10-18T10:00:00Z","message":{"role":"user","content":"start"}}`)
		ticked := anchorText([]string{"[x] SC1: first criterion", "[ ] SC2: second criterion"},
			[]string{"[ ] make precommit green"}, nil, nil, []string{"- [ ] do the work"})
		w.tickAt(w.since.Add(5*time.Minute), ticked)
		report, err := progresswindow.Measure(progresswindow.Options{
			Session: w.sid, Anchor: w.anchor, Since: progresswindow.ISO(w.since),
			Until: progresswindow.ISO(w.until), Now: progresswindow.ISO(w.now), JSON: true,
			VaultAPI: &fakeProgressVaultAPI{},
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(report.Toward).NotTo(gomega.ContainElement("Task SC1 → Goal SC2"))
	})
	ginkgo.It("classifies BUSY-NO-MOVE loop and drift", func() {
		w := newWorld()
		w.writeTranscript(
			`{"type":"user","timestamp":"2026-10-18T10:00:00Z","message":{"role":"user","content":"start"}}`,
			`{"type":"assistant","timestamp":"2026-10-18T11:46:00Z","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"gh pr checks 412"}}]}}`,
			`{"type":"user","timestamp":"2026-10-18T11:46:05Z","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"pending"}]}}`,
			`{"type":"assistant","timestamp":"2026-10-18T11:47:00Z","message":{"content":[{"type":"tool_use","id":"t2","name":"Bash","input":{"command":"gh pr checks 412"}}]}}`,
			`{"type":"user","timestamp":"2026-10-18T11:47:05Z","message":{"content":[{"type":"tool_result","tool_use_id":"t2","content":"pending"}]}}`,
			`{"type":"assistant","timestamp":"2026-10-18T11:48:00Z","message":{"content":[{"type":"tool_use","id":"t3","name":"Bash","input":{"command":"gh pr checks 412"}}]}}`,
			`{"type":"user","timestamp":"2026-10-18T11:48:05Z","message":{"content":[{"type":"tool_result","tool_use_id":"t3","content":"pending"}]}}`,
		)
		report, err := progresswindow.Measure(progresswindow.Options{
			Session: w.sid, Anchor: w.anchor, Since: progresswindow.ISO(w.since),
			Until: progresswindow.ISO(w.until), Now: progresswindow.ISO(w.now),
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(report.Verdict).To(gomega.Equal("BUSY-NO-MOVE"))
		gomega.Expect(report.Subtype).NotTo(gomega.BeNil())
		gomega.Expect(*report.Subtype).To(gomega.Equal("LOOP"))
		gomega.Expect(report.Activity.TopRepeat).NotTo(gomega.BeNil())
		gomega.Expect(report.Activity.TopRepeat.Count).To(gomega.Equal(3))
	})
})
