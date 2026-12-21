// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package goalfinishreport_test

import (
	"bytes"
	"context"
	"errors"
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

var _ = ginkgo.Describe("Finished", func() {
	ginkgo.It("requires completed status and zero open gating boxes", func() {
		gomega.Expect(goalfinishreport.Finished("completed", "\n# Success Criteria\n\n- [x] one\n")).To(gomega.BeTrue())
		gomega.Expect(goalfinishreport.Finished("completed", "\n# Success Criteria\n\n- [ ] open\n")).To(gomega.BeFalse())
		gomega.Expect(goalfinishreport.Finished("completed", "\n# Success Criteria\n\n- [/] half\n")).To(gomega.BeFalse())
		gomega.Expect(goalfinishreport.Finished("completed", "\n# Definition of Done\n\n- [ ] open\n")).To(gomega.BeFalse())
		gomega.Expect(goalfinishreport.Finished("in_progress", "\n# Success Criteria\n\n- [x] one\n")).To(gomega.BeFalse())
		gomega.Expect(goalfinishreport.Finished("", "\n# Success Criteria\n\n- [x] one\n")).To(gomega.BeFalse())
	})
	ginkgo.It("ignores open rows outside the gating sections", func() {
		body := "\n# Success Criteria\n\n- [x] one\n\n# Tasks\n\n- [ ] ~~[[Aborted Task]]~~ — aborted\n- [ ] open tracking row\n\n# Progress\n\n- [ ] note\n"
		gomega.Expect(goalfinishreport.Finished("completed", body)).To(gomega.BeTrue())
	})
	ginkgo.It("stops the gating section at the next heading", func() {
		body := "\n# Success Criteria\n\n- [x] one\n\n# Tasks\n\n- [ ] tracking\n\n# Definition of Done\n\n- [x] two\n"
		gomega.Expect(goalfinishreport.Finished("completed", body)).To(gomega.BeTrue())
	})
	ginkgo.It("fails closed when no gating heading is recognised", func() {
		gomega.Expect(goalfinishreport.Finished("completed", "\n- [ ] open\n")).To(gomega.BeFalse())
		gomega.Expect(goalfinishreport.Finished("completed", "\n- [x] done\n")).To(gomega.BeTrue())
		gomega.Expect(goalfinishreport.Finished("completed", "\n## Success Criteria\n\n- [ ] open\n")).To(gomega.BeFalse())
		gomega.Expect(goalfinishreport.Finished("completed", "\n# success criteria\n\n- [ ] open\n")).To(gomega.BeFalse())
	})
	ginkgo.It("strips fenced code blocks before reading the sections", func() {
		body := "\n# Success Criteria\n\n- [x] one\n\n```\n# Definition of Done\n- [ ] example\n```\n\n- [ ] open\n"
		gomega.Expect(goalfinishreport.Finished("completed", body)).To(gomega.BeFalse())
		fencedOpen := "\n# Success Criteria\n\n- [x] one\n\n```\n- [ ] example\n```\n"
		gomega.Expect(goalfinishreport.Finished("completed", fencedOpen)).To(gomega.BeTrue())
	})
	ginkgo.It("fails closed on an unterminated fence and handles CRLF", func() {
		gomega.Expect(goalfinishreport.Finished("completed", "\n# Success Criteria\n\n- [x] one\n\n```\n- [ ] open\n")).To(gomega.BeFalse())
		crlf := "\r\n# Success Criteria\r\n\r\n- [x] one\r\n\r\n# Tasks\r\n\r\n- [ ] tracking\r\n"
		gomega.Expect(goalfinishreport.Finished("completed", crlf)).To(gomega.BeTrue())
	})
})

// fakeGoalVaultAPI serves the goal rows and page bodies the resolver reads
// through vault-api, and an outage on demand.
type fakeGoalVaultAPI struct {
	rows    []pkg.VaultAPIRow
	bodies  map[string]string
	rowsErr error
	pageErr error
}

func (f *fakeGoalVaultAPI) ListFields(
	_ context.Context, _ string, _ []string,
) ([]pkg.VaultAPIRow, error) {
	if f.rowsErr != nil {
		return nil, f.rowsErr
	}
	return f.rows, nil
}

func (f *fakeGoalVaultAPI) Page(
	_ context.Context, _ string, id, _ string,
) (pkg.VaultAPIPage, error) {
	if f.pageErr != nil {
		return pkg.VaultAPIPage{}, f.pageErr
	}
	body, ok := f.bodies[id]
	if !ok {
		return pkg.VaultAPIPage{}, errors.New("no such page")
	}
	return pkg.VaultAPIPage{Body: body}, nil
}

type fakeVaultLister struct{ vaults []pkg.Vault }

func (l fakeVaultLister) List(context.Context) ([]pkg.Vault, error) {
	return l.vaults, nil
}

var _ = ginkgo.Describe("DefaultResolver.GoalState", func() {
	ginkgo.It("reads the goal status and body from the client", func() {
		root := ginkgo.GinkgoT().TempDir()
		api := &fakeGoalVaultAPI{
			rows: []pkg.VaultAPIRow{{
				ID: "a-goal", Title: "A Goal", Path: "24 Goals/A Goal.md", Vault: "v", Status: "completed",
			}},
			bodies: map[string]string{"a-goal": "\n# Success Criteria\n\n- [x] one\n"},
		}
		resolver := goalfinishreport.DefaultResolver{
			VaultAPI: api,
			Vaults:   fakeVaultLister{vaults: []pkg.Vault{{Name: "v", Path: root}}},
		}
		status, body, err := resolver.GoalState(context.Background(), root, "A Goal", "")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(status).To(gomega.Equal("completed"))
		gomega.Expect(body).To(gomega.ContainSubstring("- [x] one"))
	})

	ginkgo.It("matches the goal basename case-insensitively inside goalsDir", func() {
		root := ginkgo.GinkgoT().TempDir()
		api := &fakeGoalVaultAPI{
			rows: []pkg.VaultAPIRow{
				{ID: "old", Title: "A Goal", Path: "23 Goals/A Goal.md", Vault: "v", Status: "hold"},
				{ID: "new", Title: "Other Title", Path: "24 Goals/a goal.md", Vault: "v", Status: "completed"},
			},
			bodies: map[string]string{"old": "old body", "new": "new body"},
		}
		resolver := goalfinishreport.DefaultResolver{
			VaultAPI: api,
			Vaults:   fakeVaultLister{vaults: []pkg.Vault{{Name: "v", Path: root}}},
		}
		status, body, err := resolver.GoalState(context.Background(), root, "A Goal", "24 Goals")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(status).To(gomega.Equal("completed"))
		gomega.Expect(body).To(gomega.Equal("new body"))
		status, _, err = resolver.GoalState(context.Background(), root, "A Goal", "23 Goals")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(status).To(gomega.Equal("hold"))
	})
	ginkgo.It("matches a goal row when --vault is relative or symlinked and --goals-dir is absolute", func() {
		base := ginkgo.GinkgoT().TempDir()
		root := filepath.Join(base, "vault")
		goalsDir := filepath.Join(root, "24 Goals")
		gomega.Expect(os.MkdirAll(goalsDir, 0o700)).To(gomega.Succeed())
		link := filepath.Join(base, "link")
		gomega.Expect(os.Symlink(root, link)).To(gomega.Succeed())
		api := &fakeGoalVaultAPI{
			rows: []pkg.VaultAPIRow{{
				ID: "new", Title: "A Goal", Path: "24 Goals/A Goal.md", Vault: "v", Status: "completed",
			}},
			bodies: map[string]string{"new": "new body"},
		}
		resolver := goalfinishreport.DefaultResolver{
			VaultAPI: api,
			Vaults:   fakeVaultLister{vaults: []pkg.Vault{{Name: "v", Path: root}}},
		}
		status, _, err := resolver.GoalState(context.Background(), link, "A Goal", goalsDir)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(status).To(gomega.Equal("completed"))
		old, err := os.Getwd()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.Chdir(base)).To(gomega.Succeed())
		defer func() { _ = os.Chdir(old) }()
		status, _, err = resolver.GoalState(context.Background(), "vault", "A Goal", goalsDir)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(status).To(gomega.Equal("completed"))
	})
	ginkgo.It("fails closed on a vault-api outage", func() {
		root := ginkgo.GinkgoT().TempDir()
		resolver := goalfinishreport.DefaultResolver{
			VaultAPI: &fakeGoalVaultAPI{rowsErr: pkg.ErrVaultAPIUnavailable},
			Vaults:   fakeVaultLister{vaults: []pkg.Vault{{Name: "v", Path: root}}},
		}
		status, _, err := resolver.GoalState(context.Background(), root, "A Goal", "")
		gomega.Expect(err).To(gomega.MatchError(pkg.ErrVaultAPIUnavailable))
		gomega.Expect(status).To(gomega.BeEmpty())
	})
})

type fakeResolver struct {
	page     string
	tier     string
	own      *pkg.Ownership
	topic    string
	topicWhy string
	status   string
	body     string
	stateErr error
}

func (r fakeResolver) PagePath(_, _, _ string) string { return r.page }
func (r fakeResolver) KeeperAbove(_ context.Context, _, _, _ string) (string, *pkg.Ownership) {
	return r.tier, r.own
}
func (r fakeResolver) DeclaringTopic(_, _, _ string) (string, string) {
	return r.topic, r.topicWhy
}
func (r fakeResolver) GoalState(_ context.Context, _, _, _ string) (string, string, error) {
	return r.status, r.body, r.stateErr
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

var _ = ginkgo.Describe("CLI surface", func() {
	ginkgo.It("refuses missing required flags", func() {
		exit, _, errOut := run("", fakeResolver{}, &fakeRunner{})
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(errOut).To(gomega.ContainSubstring(
			"goal-finish-report.py: error: the following arguments are required: --vault, --goal"))
	})
	ginkgo.It("parses --name=value and --apply", func() {
		dir := ginkgo.GinkgoT().TempDir()
		runner := &fakeRunner{rc: 0, stdout: "stopped goal-a\n"}
		resolver := fakeResolver{
			page:   filepath.Join(dir, "24 Goals", "A Goal.md"),
			tier:   goalfinishreport.KeeperTopic,
			own:    &pkg.Ownership{Verdict: pkg.OwnershipOwner, SessionID: "tm-1"},
			status: "completed", body: "\n# Success Criteria\n\n- [x] one\n",
		}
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
		resolver := fakeResolver{
			page:   filepath.Join(dir, "24 Goals", "A Goal.md"),
			tier:   goalfinishreport.KeeperFleet,
			status: "completed", body: "\n- [x] one\n",
		}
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
	ginkgo.It("refuses a goal whose state cannot be read", func() {
		dir := ginkgo.GinkgoT().TempDir()
		resolver := fakeResolver{
			page:     filepath.Join(dir, "24 Goals", "A Goal.md"),
			tier:     goalfinishreport.KeeperFleet,
			stateErr: pkg.ErrVaultAPIUnavailable,
		}
		exit, _, errOut := run(dir, resolver, &fakeRunner{}, "--vault", dir, "--goal", "A Goal")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(errOut).To(gomega.ContainSubstring("is unreadable"))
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
