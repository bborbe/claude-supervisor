// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

// pyWhoNeedsMe runs one expression against the Python's `who-needs-me.py` with
// PROJECTS_DIR pointed at projectsRoot, and returns its stdout.
func pyWhoNeedsMe(python, expr, projectsRoot string) string {
	script, err := filepath.Abs("../../scripts/who-needs-me.py")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	prog := "import importlib.util,sys\n" +
		"spec=importlib.util.spec_from_file_location('wnm',sys.argv[1])\n" +
		"m=importlib.util.module_from_spec(spec)\n" +
		"spec.loader.exec_module(m)\n" +
		"print(" + expr + ")\n"
	cmd := exec.Command(python, "-c", prog, script)
	cmd.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1", "PROJECTS_DIR="+projectsRoot)
	out, err := cmd.CombinedOutput()
	gomega.Expect(err).NotTo(gomega.HaveOccurred(), "python: %s", out)
	return strings.TrimSpace(string(out))
}

// writeTranscript writes one transcript line carrying text and returns its path.
func writeSiblingTranscript(dir, sid, text string, mtime time.Time) string {
	gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
	line := fmt.Sprintf(
		`{"type":"assistant","message":{"content":[{"type":"text","text":%q}]}}`+"\n",
		text,
	)
	path := filepath.Join(dir, sid+".jsonl")
	gomega.Expect(os.WriteFile(path, []byte(line), 0o644)).To(gomega.Succeed())
	gomega.Expect(os.Chtimes(path, mtime, mtime)).To(gomega.Succeed())
	return path
}

var _ = ginkgo.Describe("restart-precheck sibling parity against the Python", func() {
	var python, root, projectsRoot string

	ginkgo.BeforeEach(func() {
		var err error
		python, err = exec.LookPath("python3")
		if err != nil {
			ginkgo.Skip("python3 is not installed — the Python half cannot be run here")
		}
		root = ginkgo.GinkgoT().TempDir()
		projectsRoot = filepath.Join(root, "projects")
	})

	ginkgo.It("session_transcript_age matches under a frozen mtime and an injected now", func() {
		sid := "aaaa1111-0000-4000-8000-000000000001"
		mtime := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
		writeSiblingTranscript(filepath.Join(projectsRoot, "-tmp-p"), sid, "hello", mtime)

		now := time.Date(2026, 12, 14, 10, 2, 30, 0, time.UTC)
		got, ok := managerfleet.TranscriptAge(now, sid, projectsRoot)

		// Exact, because both inputs are pinned: the mtime on disk and the clock.
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(got).To(gomega.Equal(150 * time.Second))

		// The Python reads the real clock and takes no injected now, so its value
		// is bracketed against wall time since the same mtime — not equated to the
		// Go figure, which is exact because both its inputs are pinned.
		pyAge, err := strconv.ParseFloat(pyWhoNeedsMe(python, "m.session_transcript_age("+strconv.Quote(sid)+")", projectsRoot), 64)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(pyAge).To(gomega.BeNumerically("~", time.Since(mtime).Seconds(), 5.0))
	})

	ginkgo.It("session_transcript_age reports the absent transcript as inf", func() {
		sid := "aaaa1111-0000-4000-8000-000000000002"

		_, ok := managerfleet.TranscriptAge(time.Now(), sid, projectsRoot)
		gomega.Expect(ok).To(gomega.BeFalse(), "no transcript is the inf branch")

		pyAge := pyWhoNeedsMe(python, "m.session_transcript_age("+strconv.Quote(sid)+")", projectsRoot)
		gomega.Expect(pyAge).To(gomega.Equal("inf"))
	})

	ginkgo.It("is_parked_verb agrees on a parked and a non-parked closer", func() {
		parked := "later (on the deploy): re-run the sweep"
		live := "approve: deploy prod"

		gomega.Expect(managerfleet.IsParkedVerb(parked)).To(gomega.BeTrue())
		gomega.Expect(managerfleet.IsParkedVerb(live)).To(gomega.BeFalse())

		gomega.Expect(pyWhoNeedsMe(python, "m.is_parked_verb("+strconv.Quote(parked)+")", projectsRoot)).
			To(gomega.Equal("True"))
		gomega.Expect(pyWhoNeedsMe(python, "m.is_parked_verb("+strconv.Quote(live)+")", projectsRoot)).
			To(gomega.Equal("False"))
	})

	ginkgo.It("closer_from_transcript agrees on two real transcripts with different closers", func() {
		dir := filepath.Join(projectsRoot, "-tmp-p")
		first := "bbbb2222-0000-4000-8000-000000000001"
		second := "bbbb2222-0000-4000-8000-000000000002"
		writeSiblingTranscript(dir, first, "👤 You: approve the deploy", time.Now())
		writeSiblingTranscript(dir, second, "👤 You: nothing — all good", time.Now())

		gotFirst := pkg.CloserFromTranscript(filepath.Join(dir, first+".jsonl"))
		gotSecond := pkg.CloserFromTranscript(filepath.Join(dir, second+".jsonl"))

		// Differing expected values: a constant reader fails one of these.
		gomega.Expect(gotFirst).To(gomega.Equal("approve the deploy"))
		gomega.Expect(gotSecond).To(gomega.Equal("nothing — all good"))

		pyFirst := pyWhoNeedsMe(
			python,
			"m.closer_from_transcript({'session_id': "+strconv.Quote(first)+"})",
			projectsRoot,
		)
		pySecond := pyWhoNeedsMe(
			python,
			"m.closer_from_transcript({'session_id': "+strconv.Quote(second)+"})",
			projectsRoot,
		)
		gomega.Expect(gotFirst).To(gomega.Equal(pyFirst))
		gomega.Expect(gotSecond).To(gomega.Equal(pySecond))
	})

	ginkgo.It("selects the same registry entry, and refuses the ambiguous one the same way", func() {
		sid := "cccc3333-0000-4000-8000-000000000001"
		sessionsDir := filepath.Join(root, "sessions")
		gomega.Expect(os.MkdirAll(sessionsDir, 0o755)).To(gomega.Succeed())

		// One exact match.
		rec := map[string]any{
			"sessionId": sid, "pid": os.Getpid(), "cwd": root,
			"status": "busy", "kind": "interactive", "name": "exact", "entrypoint": "cli",
		}
		body, err := json.Marshal(rec)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(filepath.Join(sessionsDir, "1.json"), body, 0o644)).To(gomega.Succeed())

		var out strings.Builder
		managerfleet.RunPrecheck(context.Background(), &out, managerfleet.PrecheckOptions{
			SessionID:    sid,
			SessionsDir:  sessionsDir,
			ProjectsRoot: projectsRoot,
			Get:          liveStoreGetter,
		})
		gomega.Expect(firstLine(out.String())).To(gomega.HavePrefix("🔄 restart-precheck"))

		// A second file claiming the same id is the ambiguity this refuses on.
		gomega.Expect(os.WriteFile(filepath.Join(sessionsDir, "2.json"), body, 0o644)).To(gomega.Succeed())
		var amb strings.Builder
		managerfleet.RunPrecheck(context.Background(), &amb, managerfleet.PrecheckOptions{
			SessionID:    sid,
			SessionsDir:  sessionsDir,
			ProjectsRoot: projectsRoot,
			Get:          liveStoreGetter,
		})
		gomega.Expect(firstLine(amb.String())).To(gomega.Equal("ambiguous-pid"))
		gomega.Expect(amb.String()).To(gomega.ContainSubstring("2 registry entries claim session "+sid))
	})
})
