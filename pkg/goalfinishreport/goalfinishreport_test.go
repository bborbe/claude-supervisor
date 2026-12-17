// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package goalfinishreport_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/goalfinishreport"
)

func TestGoalFinishReport(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "goalfinishreport suite")
}

func completedPage(extra string) string {
	return "---\nstatus: completed\n---\n# Success Criteria\n\n- [x] one\n" + extra
}

var _ = ginkgo.Describe("Finished", func() {
	ginkgo.It("requires completed status and zero open boxes", func() {
		gomega.Expect(goalfinishreport.Finished(completedPage(""))).To(gomega.BeTrue())
		gomega.Expect(goalfinishreport.Finished(completedPage("- [ ] open\n"))).To(gomega.BeFalse())
		gomega.Expect(goalfinishreport.Finished(completedPage("- [/] half\n"))).To(gomega.BeFalse())
		gomega.Expect(goalfinishreport.Finished("---\nstatus: in_progress\n---\n- [x] one\n")).To(gomega.BeFalse())
		gomega.Expect(goalfinishreport.Finished(
			"---\nstatus: in_progress\n---\nstatus: completed\n")).To(gomega.BeFalse())
		gomega.Expect(goalfinishreport.Finished("status: completed\n")).To(gomega.BeFalse())
	})
})

type fakeResolver struct {
	page     string
	tier     string
	own      *pkg.Ownership
	topic    string
	topicWhy string
}

func (r fakeResolver) PagePath(_, _, _ string) string { return r.page }
func (r fakeResolver) KeeperAbove(_ context.Context, _, _, _ string) (string, *pkg.Ownership) {
	return r.tier, r.own
}
func (r fakeResolver) DeclaringTopic(_, _, _ string) (string, string) {
	return r.topic, r.topicWhy
}

type fakeRunner struct {
	rc     int
	stdout string
	stderr string
	err    error
	cmds   [][]string
}

func (r *fakeRunner) Run(_ context.Context, argv []string) (int, string, string, error) {
	r.cmds = append(r.cmds, argv)
	return r.rc, r.stdout, r.stderr, r.err
}

func run(
	_ string, resolver goalfinishreport.Resolver, runner goalfinishreport.Runner,
	argv ...string,
) (int, string, string) {
	var stdout, stderr bytes.Buffer
	exit := goalfinishreport.RunWithDeps(
		context.Background(), argv, &stdout, &stderr, resolver, runner,
	)
	return exit, stdout.String(), stderr.String()
}

func writePage(dir, name string) {
	path := filepath.Join(dir, "24 Goals", name+".md")
	gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(path, []byte(completedPage("")), 0o600)).To(gomega.Succeed())
}

var _ = ginkgo.Describe("CLI surface", func() {
	ginkgo.It("refuses missing required flags", func() {
		exit, _, errOut := run("", fakeResolver{}, &fakeRunner{})
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(errOut).To(gomega.ContainSubstring(
			"goal-finish-report.py: error: the following arguments are required: --vault, --goal"))
	})

	ginkgo.It("parses --name=value and --apply", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writePage(dir, "A Goal")
		runner := &fakeRunner{rc: 0, stdout: "stopped goal-a\n"}
		resolver := fakeResolver{page: filepath.Join(dir, "24 Goals", "A Goal.md"),
			tier: goalfinishreport.KeeperTopic,
			own:  &pkg.Ownership{Verdict: pkg.OwnershipOwner, SessionID: "tm-1"}}
		exit, out, _ := run(dir, resolver, runner,
			"--vault="+dir, "--goal=A Goal", "--goals-dir=24 Goals", "--apply")
		gomega.Expect(exit).To(gomega.Equal(0), out)
		gomega.Expect(out).To(gomega.ContainSubstring("action: stand-down"))
		gomega.Expect(runner.cmds).To(gomega.HaveLen(3))
	})

	ginkgo.It("refuses an unknown flag", func() {
		exit, _, errOut := run("", fakeResolver{}, &fakeRunner{}, "--nope")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(errOut).To(gomega.ContainSubstring(
			"goal-finish-report.py: error: unrecognized arguments: --nope"))
	})

	ginkgo.It("prints help and exits 0", func() {
		exit, out, _ := run("", fakeResolver{}, &fakeRunner{}, "--help")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.ContainSubstring("A finished goal manager's last act"))
	})

	ginkgo.It("accepts unambiguous long-option prefixes", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writePage(dir, "A Goal")
		resolver := fakeResolver{page: filepath.Join(dir, "24 Goals", "A Goal.md"),
			tier: goalfinishreport.KeeperFleet}
		exit, out, _ := run(dir, resolver, &fakeRunner{}, "--va", dir, "--goal", "A Goal")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.ContainSubstring("report-to: fleet"))
	})

	ginkgo.It("refuses an ambiguous long-option prefix", func() {
		exit, _, errOut := run("", fakeResolver{}, &fakeRunner{}, "--go", "x")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(errOut).To(gomega.ContainSubstring(
			"goal-finish-report.py: error: ambiguous option: --go"))
	})
})

var _ = ginkgo.Describe("ReportTarget", func() {
	ginkgo.It("names a live declaring topic", func() {
		tier, subject, session, why := goalfinishreport.ReportTarget(
			context.Background(),
			fakeResolver{tier: goalfinishreport.KeeperTopic,
				own:   &pkg.Ownership{Verdict: pkg.OwnershipOwner, SessionID: "tm-1"},
				topic: "A Topic"},
			"", "A Goal", "")
		gomega.Expect(tier).To(gomega.Equal(goalfinishreport.KeeperTopic))
		gomega.Expect(subject).To(gomega.Equal("A Topic"))
		gomega.Expect(session).To(gomega.Equal("tm-1"))
		gomega.Expect(why).To(gomega.BeEmpty())
	})

	ginkgo.It("returns fleet when no topic declares the goal", func() {
		tier, subject, session, why := goalfinishreport.ReportTarget(
			context.Background(),
			fakeResolver{tier: goalfinishreport.KeeperFleet}, "", "A Goal", "")
		gomega.Expect(tier).To(gomega.Equal(goalfinishreport.KeeperFleet))
		gomega.Expect(subject).To(gomega.Equal("Fleet Manager"))
		gomega.Expect(session).To(gomega.BeEmpty())
		gomega.Expect(why).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses a cannot-tell topic with the ownership detail", func() {
		tier, subject, session, why := goalfinishreport.ReportTarget(
			context.Background(),
			fakeResolver{tier: goalfinishreport.KeeperTopic,
				own: &pkg.Ownership{Verdict: pkg.OwnershipCannotTell, Reason: "loop-unarmed",
					Session: "LIVE", Loop: "UNARMED", Detail: "detail"},
				topic: "A Topic"},
			"", "A Goal", "")
		gomega.Expect(tier).To(gomega.Equal(goalfinishreport.Undecided))
		gomega.Expect(subject).To(gomega.Equal("A Topic"))
		gomega.Expect(session).To(gomega.BeEmpty())
		gomega.Expect(why).To(gomega.ContainSubstring("cannot-tell (loop-unarmed: session LIVE, loop UNARMED); detail"))
	})

	ginkgo.It("names the placeholder when declaring topic is unreadable", func() {
		tier, subject, _, _ := goalfinishreport.ReportTarget(
			context.Background(),
			fakeResolver{tier: goalfinishreport.KeeperTopic,
				own:      &pkg.Ownership{Verdict: pkg.OwnershipOwner, SessionID: "tm-1"},
				topicWhy: "unreadable"},
			"", "A Goal", "")
		gomega.Expect(tier).To(gomega.Equal(goalfinishreport.KeeperTopic))
		gomega.Expect(subject).To(gomega.Equal("(declaring topic)"))
	})
})

var _ = ginkgo.Describe("StandDown and ClearRunning", func() {
	ginkgo.It("reports the last non-empty stderr line on refusal", func() {
		rc, msg := goalfinishreport.StandDown(context.Background(),
			&fakeRunner{rc: 1, stderr: "line1\nline2\n"}, "A Goal")
		gomega.Expect(rc).To(gomega.Equal(1))
		gomega.Expect(msg).To(gomega.Equal("line2"))
	})

	ginkgo.It("uses the last stdout line on success", func() {
		rc, msg := goalfinishreport.StandDown(context.Background(),
			&fakeRunner{rc: 0, stdout: "stopped goal-a\n"}, "A Goal")
		gomega.Expect(rc).To(gomega.Equal(0))
		gomega.Expect(msg).To(gomega.Equal("stopped goal-a"))
	})

	ginkgo.It("maps an absolute vault root to its registered name", func() {
		dir := ginkgo.GinkgoT().TempDir()
		runner := &fakeRunner{rc: 0, stdout: `[{"name":"testvault","path":"` + dir + `"}]`}
		gomega.Expect(goalfinishreport.VaultName(context.Background(), runner, dir)).
			To(gomega.Equal("testvault"))
		gomega.Expect(goalfinishreport.VaultName(context.Background(), runner, "plainname")).
			To(gomega.Equal("plainname"))
	})

	ginkgo.It("returns the last detail line when running clear fails", func() {
		runner := &fakeRunner{rc: 1, stderr: "vault-cli: refused\n"}
		gomega.Expect(goalfinishreport.ClearRunning(context.Background(), runner, "A Goal", "plain")).
			To(gomega.Equal("vault-cli: refused"))
	})
})
