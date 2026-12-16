// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package progresswindow_test

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/progresswindow"
)

func gitRun(repo string, when *time.Time, args ...string) string {
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = repo
	env := append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	if when != nil {
		stamp := when.UTC().Format("2006-01-02 15:04:05 +0000")
		env = append(env, "GIT_AUTHOR_DATE="+stamp, "GIT_COMMITTER_DATE="+stamp)
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	gomega.Expect(err).NotTo(gomega.HaveOccurred(), string(out))
	return strings.TrimSpace(string(out))
}

func initRepo() string {
	repo := ginkgo.GinkgoT().TempDir()
	gitRun(repo, nil, "init", "-q", "-b", "master")
	return repo
}

func commitFile(repo, rel, body string, when time.Time, message string) string {
	path := filepath.Join(repo, rel)
	gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(path, []byte(body), 0o644)).To(gomega.Succeed())
	gitRun(repo, nil, "add", "--", rel)
	gitRun(repo, &when, "commit", "-q", "-m", message)
	return gitRun(repo, nil, "rev-parse", "HEAD")
}

var _ = ginkgo.Describe("progress-window readers and observations", func() {
	ginkgo.It("loads transcript calls and ignores api-request-blob duplicates", func() {
		projects := ginkgo.GinkgoT().TempDir()
		proj := filepath.Join(projects, "proj")
		gomega.Expect(os.MkdirAll(proj, 0o755)).To(gomega.Succeed())
		sid := "11111111-2222-3333-4444-555555555555"
		lines := []string{
			`{"type":"user","timestamp":"2026-10-18T10:00:00Z","message":{"role":"user","content":"start"}}`,
			`{"type":"assistant","timestamp":"2026-10-18T11:50:00Z","message":{"content":[{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"/x/a.md"}}]}}`,
			`{"type":"api-request-blob","timestamp":"2026-10-18T11:50:00Z","message":{"content":[{"type":"tool_use","id":"t1x","name":"Read","input":{"file_path":"/x/a.md"}}]}}`,
			`{"type":"user","timestamp":"2026-10-18T11:50:05Z","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}`,
		}
		gomega.Expect(os.WriteFile(filepath.Join(proj, sid+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644)).To(gomega.Succeed())
		paths, err := progresswindow.FindTranscripts(projects, sid)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(paths).To(gomega.HaveLen(1))
		calls, first, err := progresswindow.LoadCalls(paths)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(calls.Values()).To(gomega.HaveLen(1))
		gomega.Expect(calls.ByID["t1"].Name).To(gomega.Equal("Read"))
		gomega.Expect(calls.ByID["t1"].ResultTS).NotTo(gomega.BeNil())
		sum := sha256.Sum256([]byte(`"ok"`))
		gomega.Expect(calls.ByID["t1"].Result).To(gomega.Equal(hex.EncodeToString(sum[:])))
		gomega.Expect(progresswindow.ISO(*first)).To(gomega.Equal("2026-10-18T10:00:00Z"))
	})

	ginkgo.It("reads the session registry", func() {
		sessions := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(filepath.Join(sessions, "1.json"),
			[]byte(`{"sessionId":"other"}`), 0o644)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(sessions, "2.json"),
			[]byte(`{"sessionId":"sid","status":"busy"}`), 0o644)).To(gomega.Succeed())
		record := progresswindow.FindRegistry(sessions, "sid")
		gomega.Expect(record).NotTo(gomega.BeNil())
		gomega.Expect(progresswindow.PyJSON(record, true, true)).To(gomega.ContainSubstring(`"status": "busy"`))
		gomega.Expect(progresswindow.FindRegistry(sessions, "missing")).To(gomega.BeNil())
	})

	ginkgo.It("runs the git readers over a real repo", func() {
		repo := initRepo()
		t1 := time.Date(2026, 10, 18, 11, 0, 0, 0, time.UTC)
		t2 := time.Date(2026, 10, 18, 11, 50, 0, 0, time.UTC)
		sha1 := commitFile(repo, "a.txt", "one\n", t1, "first")
		sha2 := commitFile(repo, "a.txt", "two\n", t2, "second")
		top := progresswindow.Toplevel(filepath.Join(repo, "a.txt"))
		gomega.Expect(top).NotTo(gomega.BeNil())
		gomega.Expect(*top).To(gomega.Equal(realPath(repo)))
		content := progresswindow.Show(repo, sha2, "a.txt")
		gomega.Expect(content).NotTo(gomega.BeNil())
		gomega.Expect(*content).To(gomega.Equal("two\n"))
		full, when := progresswindow.CommitTime(repo, sha1)
		gomega.Expect(full).NotTo(gomega.BeNil())
		gomega.Expect(progresswindow.ISO(*when)).To(gomega.Equal("2026-10-18T11:00:00Z"))
		rev := progresswindow.LastRevBefore(repo, t2.Add(-time.Minute), "a.txt")
		gomega.Expect(rev).NotTo(gomega.BeNil())
		gomega.Expect(*rev).To(gomega.Equal(sha1))
		commits, err := progresswindow.CommitsBetween(repo, t1.Add(-time.Minute), t2.Add(time.Minute), nil)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(commits).To(gomega.HaveLen(2))
		gomega.Expect(commits[0].SHA).To(gomega.Equal(sha1))
		gomega.Expect(commits[1].SHA).To(gomega.Equal(sha2))
	})

	ginkgo.It("loads coverage ratings and the digest", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "coverage.txt")
		rows := "SC1: first criterion | do the work | measured(progress 2026-10-18) | —\n" +
			"SC2: second criterion | do the work | asserted | —\n" +
			"make precommit green | none | none | create\n"
		gomega.Expect(os.WriteFile(path, []byte(rows), 0o644)).To(gomega.Succeed())
		anchor := anchorText(
			[]string{"[ ] SC1: first criterion", "[ ] SC2: second criterion"},
			[]string{"[ ] make precommit green"}, nil, nil, nil)
		ratings, digest, err := progresswindow.LoadCoverage(path, progresswindow.Boxes(anchor))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ratings).To(gomega.Equal(map[string]string{"SC1": "measured", "SC2": "asserted", "DoD1": "none"}))
		sum := sha256.Sum256([]byte(rows))
		gomega.Expect(digest).To(gomega.Equal(hex.EncodeToString(sum[:])))
	})

	ginkgo.It("grades anchor observations", func() {
		before := anchorText([]string{"[ ] SC1: first criterion", "[ ] SC2: second criterion"},
			[]string{"[ ] make precommit green"}, nil, nil, nil)
		after := anchorText([]string{"[x] SC1: first criterion", "[ ] SC2: second criterion"},
			[]string{"[ ] make precommit green"}, []string{"- 2026-10-18: note"}, nil, nil)
		when := time.Date(2026, 10, 18, 11, 50, 0, 0, time.UTC)
		obs := progresswindow.AnchorObservations(&before, &after, "abc1234", when,
			map[string]string{"SC1": "measured"}, nil, nil)
		gomega.Expect(obs).To(gomega.HaveLen(2))
		gomega.Expect(obs[0].Grade).To(gomega.Equal("A"))
		gomega.Expect(obs[0].Boxes).To(gomega.Equal([]string{"SC1"}))
		gomega.Expect(obs[0].Text).To(gomega.Equal("SC1 ticked — coverage measured"))
		gomega.Expect(obs[1].Kind).To(gomega.Equal("progress-entry"))
		gomega.Expect(obs[1].Grade).To(gomega.Equal("C"))
		taskEdit := progresswindow.AnchorObservations(&before, &after, "abc1234", when, nil, nil, nil)
		gomega.Expect(taskEdit).NotTo(gomega.BeEmpty())
		unrated := progresswindow.AnchorObservations(&before, &after, "abc1234", when, nil, nil, nil)
		gomega.Expect(unrated[0].Text).To(gomega.Equal("SC1 ticked — rating unavailable"))
	})

	ginkgo.It("grades code commits and the worktree", func() {
		repo := initRepo()
		when := time.Date(2026, 10, 18, 11, 50, 0, 0, time.UTC)
		path := filepath.Join(repo, "src.txt")
		sha := commitFile(repo, "src.txt", "hello\nworld\n", when, "change SC1")
		resolved, err := filepath.EvalSymlinks(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		written := map[string]bool{resolved: true}
		obs, err := progresswindow.CodeObservations(repo, when.Add(-time.Minute), when.Add(time.Minute), written)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(obs).To(gomega.HaveLen(1))
		gomega.Expect(obs[0].Grade).To(gomega.Equal("B"))
		gomega.Expect(obs[0].Ref).To(gomega.Equal(sha))
		gomega.Expect(obs[0].Boxes).To(gomega.Equal([]string{"SC1"}))
		gomega.Expect(obs[0].Text).To(gomega.ContainSubstring("+2 −0"))
		gomega.Expect(os.WriteFile(path, []byte("hello\nworld\nmore\n"), 0o644)).To(gomega.Succeed())
		diff := progresswindow.WorktreeObservation(repo, written, when)
		gomega.Expect(diff).NotTo(gomega.BeNil())
		gomega.Expect(diff.Kind).To(gomega.Equal("diff"))
		gomega.Expect(diff.Text).To(gomega.ContainSubstring("uncommitted +1 −0 across 1 file(s)"))
	})

	ginkgo.It("evaluates claims", func() {
		when := time.Date(2026, 10, 18, 11, 50, 0, 0, time.UTC)
		startBoxes := progresswindow.Boxes(anchorText(
			[]string{"[ ] SC1: first criterion", "[ ] SC2: second criterion"},
			[]string{"[ ] make precommit green"}, nil, nil, nil))
		known := map[string]bool{"SC1": true, "SC2": true, "DoD1": true}
		obs := []progresswindow.Observation{{
			Grade: "A", Kind: "tick", Ref: "abc1234", TS: "2026-10-18T11:50:00Z",
			Boxes: []string{"SC1"}, Text: "SC1 ticked — coverage measured",
		}}
		none := progresswindow.EvaluateClaim(nil, obs, startBoxes, known, nil, nil, "/vault", when, nil)
		gomega.Expect(none.Result).To(gomega.Equal("none filed"))
		invalid := "not json"
		bad := progresswindow.EvaluateClaim(&invalid, obs, startBoxes, known, nil, nil, "/vault", when, nil)
		gomega.Expect(bad.Result).To(gomega.Equal("rejected:narrative"))
		asserted := `{"box":"SC1","kind":"test","ref":"x"}`
		gomega.Expect(progresswindow.EvaluateClaim(&asserted, obs, startBoxes, known, nil, nil, "/vault", when, nil).Result).
			To(gomega.Equal("rejected:asserted"))
		backed := `{"box":"SC1","kind":"tick","ref":"abc1234"}`
		result := progresswindow.EvaluateClaim(&backed, obs, startBoxes, known, nil, nil, "/vault", when, nil)
		gomega.Expect(result.Result).To(gomega.Equal("backed"))
		gomega.Expect(*result.Grade).To(gomega.Equal("A"))
		wrongBox := `{"box":"SC2","kind":"tick","ref":"abc1234"}`
		gomega.Expect(progresswindow.EvaluateClaim(&wrongBox, obs, startBoxes, known, nil, nil, "/vault", when, nil).Result).
			To(gomega.Equal("rejected:asserted"))
		outOfScope := `{"box":"SC1","kind":"tick","ref":"abc1234","repo":"/elsewhere"}`
		gomega.Expect(progresswindow.EvaluateClaim(&outOfScope, obs, startBoxes, known, nil, nil, "/vault", when, nil).Result).
			To(gomega.Equal("rejected:out-of-scope"))
		predates := `{"box":"SC1","kind":"progress-entry","ref":"did the thing"}`
		gomega.Expect(progresswindow.EvaluateClaim(&predates, obs, startBoxes, known, nil, nil, "/vault", when,
			[]string{"- 2026-10-18: did the thing"}).Result).To(gomega.Equal("rejected:predates-window"))
	})
})

func realPath(path string) string {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return path
	}
	return resolved
}
