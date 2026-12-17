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

var _ = ginkgo.Describe("progress-window readers", func() {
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

	ginkgo.It("skips malformed lines and reads long lines", func() {
		projects := ginkgo.GinkgoT().TempDir()
		proj := filepath.Join(projects, "proj")
		gomega.Expect(os.MkdirAll(proj, 0o755)).To(gomega.Succeed())
		sid := "11111111-2222-3333-4444-666666666666"
		longContent := strings.Repeat("x", 2*1024*1024)
		lines := []string{
			`not json`,
			`{"type":"assistant","isSidechain":true,"timestamp":"2026-10-18T09:00:00Z","message":{"content":[{"type":"tool_use","id":"side","name":"Read","input":{}}]}}`,
			`{"type":"assistant","timestamp":"2026-10-18T10:00:00Z","message":{"content":[{"type":"tool_use","id":"long","name":"Read","input":{"file_path":"/x/b.md"}}]}}`,
			`{"type":"user","timestamp":"2026-10-18T10:00:05Z","message":{"content":[{"type":"tool_result","tool_use_id":"long","content":"` + longContent + `"}]}}`,
		}
		gomega.Expect(os.WriteFile(filepath.Join(proj, sid+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644)).To(gomega.Succeed())
		paths, err := progresswindow.FindTranscripts(projects, sid)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		calls, first, err := progresswindow.LoadCalls(paths)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(calls.Values()).To(gomega.HaveLen(1))
		gomega.Expect(calls.ByID["long"].ResultTS).NotTo(gomega.BeNil())
		gomega.Expect(progresswindow.ISO(*first)).To(gomega.Equal("2026-10-18T10:00:00Z"))
	})

	ginkgo.It("reports an unreadable transcript", func() {
		projects := ginkgo.GinkgoT().TempDir()
		proj := filepath.Join(projects, "proj")
		gomega.Expect(os.MkdirAll(proj, 0o755)).To(gomega.Succeed())
		sid := "11111111-2222-3333-4444-777777777777"
		gomega.Expect(os.Symlink(filepath.Join(proj, "missing"), filepath.Join(proj, sid+".jsonl"))).To(gomega.Succeed())
		_, err := progresswindow.FindTranscripts(projects, sid)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("transcript unreadable"))
	})

	ginkgo.It("skips malformed registry records", func() {
		sessions := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(filepath.Join(sessions, "1.json"),
			[]byte(`not json`), 0o644)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(sessions, "2.json"),
			[]byte(`{"sessionId":"sid","status":"idle"}`), 0o644)).To(gomega.Succeed())
		record := progresswindow.FindRegistry(sessions, "sid")
		gomega.Expect(record).NotTo(gomega.BeNil())
		gomega.Expect(progresswindow.PyJSON(record, true, true)).To(gomega.ContainSubstring(`"status": "idle"`))
	})

	ginkgo.It("excludes both self invocation spellings", func() {
		for _, command := range []string{"python3 progress-window.py --session s", "claude-wrapper progress-window --session s --json"} {
			call := &progresswindow.Call{Name: "Bash", Input: map[string]any{"command": command}}
			gomega.Expect(progresswindow.IsSelf(call)).To(gomega.BeTrue(), command)
		}
	})
})

func realPath(path string) string {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return path
	}
	return resolved
}
