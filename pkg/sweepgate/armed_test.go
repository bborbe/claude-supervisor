// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	armedLiveSession = "11111111-1111-4111-8111-111111111111"
	armedDeadSession = "22222222-2222-4222-8222-222222222222"
)

// armedFixture is one temp tree holding the three stores an arm writes, over the
// checked-in fixture vault (`Parity Goal` in 24 Goals, `Parity Topic` in 23 Topics).
type armedFixture struct {
	cfg Config
}

// newArmedFixture builds the tree and registers the live session under this
// process's own pid, which is the one pid a test can rely on being alive.
func newArmedFixture() *armedFixture {
	dir := ginkgo.GinkgoT().TempDir()
	fixture := &armedFixture{cfg: withDiskSources(Config{
		Vault:            filepath.Join("..", "..", "testdata", "sweepgate", "vault"),
		StateDir:         filepath.Join(dir, "state"),
		WorkerManagerDir: filepath.Join(dir, "worker-manager"),
		RegistryDir:      filepath.Join(dir, "sessions"),
		Armed:            true,
	})}
	for _, sub := range []string{fixture.cfg.StateDir, fixture.cfg.WorkerManagerDir, fixture.cfg.RegistryDir} {
		gomega.Expect(os.MkdirAll(sub, 0o700)).To(gomega.Succeed())
	}
	fixture.write(fixture.cfg.RegistryDir, "live.json",
		fmt.Sprintf(`{"sessionId":%q,"pid":%d,"status":"idle"}`, armedLiveSession, os.Getpid()))
	return fixture
}

// write puts one file into a fixture directory.
func (f *armedFixture) write(dir, name, body string) {
	gomega.Expect(os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600)).To(gomega.Succeed())
}

// register writes the session's own registration: the subject it manages, on
// which branch, in which vault. The fixture vault's directory is `vault`.
func (f *armedFixture) register(session, subject, branch, vault string) {
	f.write(f.cfg.WorkerManagerDir, session+".json",
		fmt.Sprintf(`{"subject":%q,"branch":%q,"vault":%q}`, subject, branch, vault))
}

// alive lists a second session in the registry under this process's pid.
func (f *armedFixture) alive(session string) {
	f.write(f.cfg.RegistryDir, session+".json",
		fmt.Sprintf(`{"sessionId":%q,"pid":%d,"status":"idle"}`, session, os.Getpid()))
}

// aliveIn lists a session in the registry under this process's pid, running in
// the given working directory.
func (f *armedFixture) aliveIn(session, cwd string) {
	f.write(f.cfg.RegistryDir, session+".json",
		fmt.Sprintf(`{"sessionId":%q,"pid":%d,"status":"idle","cwd":%q}`, session, os.Getpid(), cwd))
}

// arm writes the `.session` marker `manager-liveness.py --arm` writes.
func (f *armedFixture) arm(key, session string) {
	f.write(f.cfg.StateDir, key+".session", session+"\n")
}

// goalPageIn points the fixture at a temp vault holding one goal page whose
// frontmatter carries the given lines, and returns the vault's base name for
// registration.
func (f *armedFixture) goalPageIn(frontmatter string) string {
	vault := ginkgo.GinkgoT().TempDir()
	writeGoalPage(vault, frontmatter)
	f.cfg.Vault = vault
	return filepath.Base(vault)
}

// writeGoalPage writes the fixture goal page into a vault directory.
func writeGoalPage(vault, frontmatter string) {
	dir := filepath.Join(vault, "24 Goals")
	gomega.Expect(os.MkdirAll(dir, 0o700)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(filepath.Join(dir, "Parity Goal.md"),
		[]byte("---\n"+frontmatter+"---\n\n# Parity Goal\n"), 0o600)).To(gomega.Succeed())
}

var _ = ginkgo.Describe("ArmedSubjects", func() {
	var (
		ctx     context.Context
		fixture *armedFixture
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		fixture = newArmedFixture()
	})

	ginkgo.It("lists a goal a live manager armed, though no list configures it", func() {
		fixture.register(armedLiveSession, "Parity Goal", "goal", "vault")
		fixture.arm("goal--parity-goal", armedLiveSession)

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.Equal([]string{"Parity Goal"}))
		gomega.Expect(withheld).To(gomega.BeEmpty())
	})

	ginkgo.It("lists a goal and a topic the same way", func() {
		fixture.alive(armedDeadSession)
		fixture.register(armedLiveSession, "Parity Goal", "goal", "vault")
		fixture.arm("goal--parity-goal", armedLiveSession)
		fixture.register(armedDeadSession, "Parity Topic", "topic", "vault")
		fixture.arm("topic--parity-topic", armedDeadSession)

		subjects, _ := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.Equal([]string{"Parity Goal", "Parity Topic"}))
	})

	ginkgo.It("answers nothing armed, and nothing withheld, when no marker exists", func() {
		fixture.register(armedLiveSession, "Parity Goal", "goal", "vault")

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.BeEmpty())
	})

	ginkgo.It("omits, silently, a subject whose arming session is not live", func() {
		fixture.register(armedDeadSession, "Parity Goal", "goal", "vault")
		fixture.arm("goal--parity-goal", armedDeadSession)

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.BeEmpty())
	})

	ginkgo.It("omits a session the registry lists with no running pid", func() {
		fixture.write(fixture.cfg.RegistryDir, "dead.json",
			fmt.Sprintf(`{"sessionId":%q,"pid":0,"status":"idle"}`, armedDeadSession))
		fixture.register(armedDeadSession, "Parity Goal", "goal", "vault")
		fixture.arm("goal--parity-goal", armedDeadSession)

		subjects, _ := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
	})

	ginkgo.It("withholds a same-named subject armed by a manager of another vault", func() {
		// Both stores are global to the machine: a manager in another vault arming
		// `Parity Goal` writes the same marker name. This vault has that page too,
		// and ticking it would wake the other vault's manager on this vault's rows.
		fixture.register(armedLiveSession, "Parity Goal", "goal", "seibert-brogrammers")
		fixture.arm("goal--parity-goal", armedLiveSession)

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.ConsistOf(
			"goal--parity-goal (armed in vault seibert-brogrammers)"))
	})

	ginkgo.It("matches the vault by name across a path, a case and a retired name", func() {
		fixture.cfg.Vault = filepath.Join("..", "..", "testdata", "sweepgate", "vault") + "/"
		fixture.register(armedLiveSession, "Parity Goal", "goal", "/srv/vaults/VAULT")
		fixture.arm("goal--parity-goal", armedLiveSession)

		subjects, _ := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.Equal([]string{"Parity Goal"}))
		gomega.Expect(vaultName("Personal")).To(gomega.Equal("private-personal"))
		gomega.Expect(vaultName("brogrammers")).To(gomega.Equal("seibert-brogrammers"))
		gomega.Expect(vaultName("seibert-personal")).To(gomega.Equal("seibert-personal"))
		gomega.Expect(vaultName("")).To(gomega.Equal("(none)"))
	})

	ginkgo.It("names an unregistered arming session's subject from the vault's own page", func() {
		// The arm wrote the marker; no resolution ever wrote a registration. The
		// session runs inside this vault, and the vault has exactly one goal page
		// that slugs to the marker.
		vault, err := filepath.Abs(fixture.cfg.Vault)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		fixture.aliveIn(armedDeadSession, filepath.Join(vault, "24 Goals"))
		fixture.arm("goal--parity-goal", armedDeadSession)

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.Equal([]string{"Parity Goal"}))
		gomega.Expect(withheld).To(gomega.BeEmpty())
	})

	ginkgo.It("names an unregistered topic the same way", func() {
		vault, err := filepath.Abs(fixture.cfg.Vault)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		fixture.aliveIn(armedDeadSession, vault)
		fixture.arm("topic--parity-topic", armedDeadSession)

		subjects, _ := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.Equal([]string{"Parity Topic"}))
	})

	ginkgo.It("withholds an unregistered arming session that runs outside this vault", func() {
		// Without a registration nothing but the working directory says which
		// vault the manager belongs to; another vault's manager must not get a
		// same-named page here ticked as its own.
		fixture.aliveIn(armedDeadSession, ginkgo.GinkgoT().TempDir())
		fixture.arm("goal--parity-goal", armedDeadSession)

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.ConsistOf(
			"goal--parity-goal (arming session has no registration and does not run in this vault)"))
	})

	ginkgo.It("withholds an unregistered arming session whose registry record has no cwd", func() {
		fixture.arm("goal--parity-goal", armedLiveSession)

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.HaveLen(1))
	})

	// The seibert family: every `seibert-*` vault's sessions run from one
	// session_project_dir, so a manager of this vault legitimately runs outside it.
	ginkgo.It("admits an unregistered manager running in the vault's session_project_dir", func() {
		projectDir := ginkgo.GinkgoT().TempDir()
		fixture.cfg.SessionProjectDir = projectDir
		fixture.aliveIn(armedDeadSession, projectDir)
		fixture.arm("goal--parity-goal", armedDeadSession)

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.Equal([]string{"Parity Goal"}))
		gomega.Expect(withheld).To(gomega.BeEmpty())
	})

	ginkgo.It("still withholds a cwd that is neither the vault nor its session_project_dir", func() {
		// Widening the check must not widen it to "anywhere": a manager of a third
		// vault, running in its own directory, must not tick this vault's page.
		fixture.cfg.SessionProjectDir = ginkgo.GinkgoT().TempDir()
		fixture.aliveIn(armedDeadSession, ginkgo.GinkgoT().TempDir())
		fixture.arm("goal--parity-goal", armedDeadSession)

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.ConsistOf(
			"goal--parity-goal (arming session has no registration and does not run in this vault)"))
	})

	ginkgo.It("does not widen admission when no session_project_dir is configured", func() {
		fixture.cfg.SessionProjectDir = ""
		fixture.aliveIn(armedDeadSession, ginkgo.GinkgoT().TempDir())
		fixture.arm("goal--parity-goal", armedDeadSession)

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.HaveLen(1))
	})

	ginkgo.It("lets two gates sharing one session_project_dir tick only their own page", func() {
		// Both seibert vaults' managers run from the same project dir, so the cwd
		// cannot tell them apart. The page lookup is what must: each gate resolves
		// the marker's slug in ITS OWN goals folder, so a vault without that page
		// withholds rather than ticking the sibling's.
		projectDir := ginkgo.GinkgoT().TempDir()
		otherVault := ginkgo.GinkgoT().TempDir()
		goalsDir := filepath.Join(otherVault, "24 Goals")
		gomega.Expect(os.MkdirAll(goalsDir, 0o700)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(goalsDir, "Other Goal.md"), []byte("# Other\n"), 0o600)).
			To(gomega.Succeed())

		fixture.aliveIn(armedDeadSession, projectDir)
		fixture.arm("goal--parity-goal", armedDeadSession)
		fixture.cfg.SessionProjectDir = projectDir
		thisVault := fixture.cfg

		siblingCfg := thisVault
		siblingCfg.Vault = otherVault

		ownSubjects, ownWithheld := ArmedSubjects(ctx, thisVault)
		siblingSubjects, siblingWithheld := ArmedSubjects(ctx, siblingCfg)

		gomega.Expect(ownSubjects).To(gomega.Equal([]string{"Parity Goal"}))
		gomega.Expect(ownWithheld).To(gomega.BeEmpty())
		gomega.Expect(siblingSubjects).To(gomega.BeEmpty())
		gomega.Expect(siblingWithheld).To(gomega.ConsistOf(
			"goal--parity-goal (no goal page in this vault)"))
	})

	ginkgo.It("refuses an arm whose slug a sibling vault sharing the project dir also holds", func() {
		// The real cross-tick: every seibert vault's sessions run from ONE directory,
		// so an unregistered arm says "some seibert vault" and nothing more. When a
		// sibling holds a page with the same slug, ticking here would wake this
		// vault's manager on a page the other vault's manager armed. Neither gate may
		// guess — both refuse, and the reason names the sibling.
		projectDir := ginkgo.GinkgoT().TempDir()
		otherVault := ginkgo.GinkgoT().TempDir()
		goalsDir := filepath.Join(otherVault, "24 Goals")
		gomega.Expect(os.MkdirAll(goalsDir, 0o700)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(goalsDir, "Parity Goal.md"), []byte("# Parity\n"), 0o600)).
			To(gomega.Succeed())

		fixture.aliveIn(armedDeadSession, projectDir)
		fixture.arm("goal--parity-goal", armedDeadSession)
		fixture.cfg.SessionProjectDir = projectDir
		fixture.cfg.SiblingVaults = []string{otherVault}

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.HaveLen(1))
		gomega.Expect(withheld[0]).To(gomega.ContainSubstring("shares its session_project_dir"))
		gomega.Expect(withheld[0]).To(gomega.ContainSubstring(filepath.Base(otherVault)))
	})

	ginkgo.It("still admits when the sibling vault holds no page with that slug", func() {
		// The refusal above must not become a blanket ban on a shared project dir:
		// a sibling without the page leaves the arm unambiguous.
		projectDir := ginkgo.GinkgoT().TempDir()
		otherVault := ginkgo.GinkgoT().TempDir()
		goalsDir := filepath.Join(otherVault, "24 Goals")
		gomega.Expect(os.MkdirAll(goalsDir, 0o700)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(goalsDir, "Other Goal.md"), []byte("# Other\n"), 0o600)).
			To(gomega.Succeed())

		fixture.aliveIn(armedDeadSession, projectDir)
		fixture.arm("goal--parity-goal", armedDeadSession)
		fixture.cfg.SessionProjectDir = projectDir
		fixture.cfg.SiblingVaults = []string{otherVault}

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.Equal([]string{"Parity Goal"}))
		gomega.Expect(withheld).To(gomega.BeEmpty())
	})

	ginkgo.It("withholds an unregistered arm whose slug matches no page of that branch", func() {
		vault, err := filepath.Abs(fixture.cfg.Vault)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		fixture.aliveIn(armedDeadSession, vault)
		fixture.arm("goal--parity-topic", armedDeadSession)

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.ConsistOf(
			"goal--parity-topic (no goal page in this vault)"))
	})

	ginkgo.It("keeps a subject whose page carries running: true even with a planted marker", func() {
		// The page's `running` field is the only stand-down signal: the stop path
		// no longer writes `.stopped`, so a leftover marker is not a decision.
		vault := fixture.goalPageIn("running: true\n")
		fixture.register(armedLiveSession, "Parity Goal", "goal", vault)
		fixture.arm("goal--parity-goal", armedLiveSession)
		fixture.write(fixture.cfg.StateDir, "goal--parity-goal.stopped", "")

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.Equal([]string{"Parity Goal"}))
		gomega.Expect(withheld).To(gomega.BeEmpty())
	})

	ginkgo.It("keeps a subject whose page has no running field", func() {
		// An absent `running` is never a stand-down: the field was written by the
		// cutover, and reading absence as stopped would retire every pre-cutover
		// subject on deploy.
		vault := fixture.goalPageIn("status: in_progress\n")
		fixture.register(armedLiveSession, "Parity Goal", "goal", vault)
		fixture.arm("goal--parity-goal", armedLiveSession)

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.Equal([]string{"Parity Goal"}))
		gomega.Expect(withheld).To(gomega.BeEmpty())
	})

	ginkgo.It("withholds a marker whose session has since registered another subject", func() {
		// The session is running, but it no longer manages this subject.
		fixture.register(armedLiveSession, "Parity Topic", "topic", "vault")
		fixture.arm("goal--parity-goal", armedLiveSession)

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.ConsistOf(
			"goal--parity-goal (arming session now registers another subject)"))
	})

	ginkgo.It("omits, silently, a subject whose page carries running: false", func() {
		vault := fixture.goalPageIn("running: false\n")
		fixture.register(armedLiveSession, "Parity Goal", "goal", vault)
		fixture.arm("goal--parity-goal", armedLiveSession)

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.BeEmpty())
	})

	// Completing a page removes `running`, so neither field below says "stopped".
	ginkgo.DescribeTable("omits, silently, a subject whose page is finished",
		func(frontmatter string) {
			vault := fixture.goalPageIn(frontmatter)
			fixture.register(armedLiveSession, "Parity Goal", "goal", vault)
			fixture.arm("goal--parity-goal", armedLiveSession)

			subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

			gomega.Expect(subjects).To(gomega.BeEmpty())
			gomega.Expect(withheld).To(gomega.BeEmpty())
		},
		ginkgo.Entry("completed with no running field", "status: completed\n"),
		ginkgo.Entry("aborted with no running field", "status: aborted\n"),
		ginkgo.Entry("completed and flagged by the operator",
			"status: completed\nflag: true\nflag_set_by: operator\n"),
		ginkgo.Entry("completed with a leftover running: true", "status: completed\nrunning: true\n"),
	)

	ginkgo.It("keeps a sleeping subject, which the wake guard refuses on its own", func() {
		fixture.register(armedLiveSession, "Parity Goal", "goal", "vault")
		fixture.arm("goal--parity-goal", armedLiveSession)
		fixture.write(fixture.cfg.StateDir, "goal--parity-goal.sleeping", "2020-01-01T00:00:00Z")

		subjects, _ := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.Equal([]string{"Parity Goal"}))
	})

	ginkgo.It("withholds and names an armed subject with no page in this vault", func() {
		fixture.register(armedLiveSession, "Goal With No Page", "goal", "vault")
		fixture.arm("goal--goal-with-no-page", armedLiveSession)

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.ConsistOf(
			"goal--goal-with-no-page (no goal page in this vault)"))
	})

	ginkgo.It("withholds a subject armed on a branch its page is not", func() {
		// `Parity Topic` is a topic page; an arm recorded as `goal` names no goal.
		fixture.register(armedLiveSession, "Parity Topic", "goal", "vault")
		fixture.arm("goal--parity-topic", armedLiveSession)

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.HaveLen(1))
	})

	ginkgo.It("ignores the fleet and task tiers and an unbranched marker", func() {
		fixture.register(armedLiveSession, "Fleet Manager", "fleet", "vault")
		fixture.arm("fleet--fleet-manager", armedLiveSession)
		fixture.arm("task--parity-goal", armedLiveSession)
		fixture.arm("parity-goal", armedLiveSession)

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.BeEmpty())
	})

	ginkgo.It("withholds a marker whose registration is not JSON", func() {
		fixture.write(fixture.cfg.WorkerManagerDir, armedLiveSession+".json", `{not json`)
		fixture.arm("goal--parity-goal", armedLiveSession)

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.HaveLen(1))
	})

	ginkgo.It("answers nothing on a cancelled context, never a partial list", func() {
		fixture.register(armedLiveSession, "Parity Goal", "goal", "vault")
		fixture.arm("goal--parity-goal", armedLiveSession)
		cancelled, cancel := context.WithCancel(ctx)
		cancel()

		subjects, withheld := ArmedSubjects(cancelled, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.BeEmpty())
	})

	ginkgo.It("names an unreadable registry instead of reporting nothing armed", func() {
		// An unreadable registry and a machine with no managers must not log the
		// same `armed=0`.
		fixture.register(armedLiveSession, "Parity Goal", "goal", "vault")
		fixture.arm("goal--parity-goal", armedLiveSession)
		fixture.cfg.RegistryDir = filepath.Join(fixture.cfg.RegistryDir, "missing")

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.ConsistOf(
			"session registry unreadable (" + fixture.cfg.RegistryDir + ")"))
	})

	ginkgo.It("answers nothing withheld for a readable registry that lists no session", func() {
		gomega.Expect(os.Remove(filepath.Join(fixture.cfg.RegistryDir, "live.json"))).To(gomega.Succeed())
		fixture.register(armedLiveSession, "Parity Goal", "goal", "vault")
		fixture.arm("goal--parity-goal", armedLiveSession)

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("TickSubjects", func() {
	var (
		ctx     context.Context
		fixture *armedFixture
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		fixture = newArmedFixture()
		fixture.register(armedLiveSession, "Parity Goal", "goal", "vault")
		fixture.arm("goal--parity-goal", armedLiveSession)
	})

	ginkgo.It("puts the configured subjects first and appends the armed ones", func() {
		fixture.cfg.Subjects = []string{"Parity Topic"}

		subjects, _ := TickSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.Equal([]string{"Parity Topic", "Parity Goal"}))
	})

	ginkgo.It("lists a subject once when it is both configured and armed", func() {
		fixture.cfg.Subjects = []string{"parity goal"}

		subjects, _ := TickSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.Equal([]string{"parity goal"}))
	})

	ginkgo.It("answers the configured list verbatim when armed subjects are off", func() {
		// The off position is the rollback: no de-duplication, no armed subjects.
		fixture.cfg.Subjects = []string{"Parity Topic", "parity topic"}
		fixture.cfg.Armed = false

		subjects, _ := TickSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.Equal([]string{"Parity Topic", "parity topic"}))
	})
})

var _ = ginkgo.Describe("the runner ticks an armed goal no list configures", func() {
	ginkgo.It("writes the goal's tick file and logs the enumeration", func() {
		fixture := newArmedFixture()
		fixture.register(armedLiveSession, "Parity Goal", "goal", "vault")
		fixture.arm("goal--parity-goal", armedLiveSession)
		dir := ginkgo.GinkgoT().TempDir()
		collector := &lineCollector{}
		cfg := fixture.cfg
		cfg.SettledDir = filepath.Join(dir, "settled")
		cfg.FeedDir = filepath.Join(dir, "feed")
		cfg.HoldsPath = filepath.Join(dir, "holds.json")
		cfg.PredispatchDir = filepath.Join(dir, "predispatch")
		cfg.HeartbeatDir = filepath.Join(dir, "heartbeat")
		cfg.ToolMarkerDir = filepath.Join(dir, "tools")
		cfg.TranscriptDir = filepath.Join(dir, "projects")
		cfg.StoreURL = "http://127.0.0.1:1"
		cfg.Now = fixedClock()
		cfg.Interval = 50 * time.Millisecond
		cfg.ReadTimeout = 2 * time.Second
		cfg.Logf = collector.logf

		runner, err := NewTickRunner(cfg)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- runner.Run(ctx) }()

		tickPath := filepath.Join(cfg.StateDir, "parity-goal.tick.txt")
		gomega.Eventually(func() bool {
			_, statErr := os.Stat(tickPath)
			return statErr == nil
		}, 2*time.Second, 10*time.Millisecond).Should(gomega.BeTrue())
		gomega.Expect(collector.count(
			"sweep-gate subjects: configured=0 armed=1 added=1 [Parity Goal]",
		)).To(gomega.BeNumerically(">=", 1))
		// The first tick of a newly armed subject is a baseline: it reads as a
		// change because nothing is stored, and it must wake nobody.
		// Eventually: the tick file lands before the tick returns its verdict.
		gomega.Eventually(func() int {
			return collector.count(
				"sweep-gate Parity Goal: WAKE skipped (baseline tick of a newly armed subject)")
		}, 2*time.Second, 10*time.Millisecond).Should(gomega.Equal(1))
		gomega.Expect(collector.count("WAKE ok")).To(gomega.Equal(0))
		gomega.Expect(collector.count("WAKE failed")).To(gomega.Equal(0))

		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			ginkgo.Fail("runner did not stop after cancel")
		}
	})

	ginkgo.It("logs armed=0 on a pass that finds nothing armed", func() {
		fixture := newArmedFixture()
		collector := &lineCollector{}
		cfg := fixture.cfg
		cfg.Logf = collector.logf
		runner := &TickRunner{Base: cfg, Logf: collector.logf}

		gomega.Expect(runner.passConfigs(context.Background())).To(gomega.BeEmpty())
		gomega.Expect(collector.count(
			"sweep-gate subjects: configured=0 armed=0 added=0 []",
		)).To(gomega.Equal(1))
		gomega.Expect(collector.count("withheld=")).To(gomega.Equal(0))
	})

	ginkgo.It("logs each withheld marker and its reason", func() {
		fixture := newArmedFixture()
		fixture.register(armedLiveSession, "Parity Goal", "goal", "another-vault")
		fixture.arm("goal--parity-goal", armedLiveSession)
		collector := &lineCollector{}
		cfg := fixture.cfg
		cfg.Logf = collector.logf
		runner := &TickRunner{Base: cfg, Logf: collector.logf}

		gomega.Expect(runner.passConfigs(context.Background())).To(gomega.BeEmpty())
		gomega.Expect(collector.count(
			"sweep-gate subjects: withheld=1 [goal--parity-goal (armed in vault another-vault)]",
		)).To(gomega.Equal(1))
	})

	ginkgo.It("wakes a configured subject on its first tick, as before", func() {
		// The baseline rule is for subjects a pass derived from an arm; a subject
		// the operator configured keeps its wake-on-first-tick behaviour.
		collector := &lineCollector{}
		dir := ginkgo.GinkgoT().TempDir()
		cfg := newArmedFixture().cfg
		cfg.Armed = false
		cfg.Subject = "Parity Goal"
		cfg.SettledDir = filepath.Join(dir, "settled")
		cfg.FeedDir = filepath.Join(dir, "feed")
		cfg.HoldsPath = filepath.Join(dir, "holds.json")
		cfg.PredispatchDir = filepath.Join(dir, "predispatch")
		cfg.HeartbeatDir = filepath.Join(dir, "heartbeat")
		cfg.ToolMarkerDir = filepath.Join(dir, "tools")
		cfg.TranscriptDir = filepath.Join(dir, "projects")
		cfg.StoreURL = "http://127.0.0.1:1"
		cfg.Now = fixedClock()
		cfg.ReadTimeout = 2 * time.Second
		cfg.Wake = func(context.Context, string, string) string { return "WOKEN pane-armed" }
		cfg.Logf = collector.logf
		runner := &TickRunner{Logf: collector.logf}

		runner.tickSubject(context.Background(), cfg, nil)

		gomega.Expect(collector.count("WAKE ok")).To(gomega.Equal(1))
		gomega.Expect(collector.count("WAKE skipped")).To(gomega.Equal(0))
	})

	ginkgo.It("ticks nothing extra, and logs nothing, when armed subjects are off", func() {
		fixture := newArmedFixture()
		fixture.register(armedLiveSession, "Parity Goal", "goal", "vault")
		fixture.arm("goal--parity-goal", armedLiveSession)
		collector := &lineCollector{}
		cfg := fixture.cfg
		cfg.Armed = false
		cfg.Logf = collector.logf

		runner := &TickRunner{Base: cfg, Logf: collector.logf}

		gomega.Expect(runner.passConfigs(context.Background())).To(gomega.BeEmpty())
		gomega.Expect(collector.count("sweep-gate subjects")).To(gomega.Equal(0))
	})
})

var _ = ginkgo.Describe("baselineTick", func() {
	var (
		runner    *TickRunner
		cfg       Config
		statePath string
	)

	// age writes the state file and dates it that far before the fixed clock.
	age := func(d time.Duration) {
		gomega.Expect(os.WriteFile(statePath, []byte(`{"digest":"x"}`), 0o600)).To(gomega.Succeed())
		stamp := time.Time(fixedClock().Now()).Add(-d)
		gomega.Expect(os.Chtimes(statePath, stamp, stamp)).To(gomega.Succeed())
	}

	ginkgo.BeforeEach(func() {
		runner = &TickRunner{Interval: 15 * time.Minute}
		cfg = Config{Now: fixedClock(), newlyArmed: true}
		statePath = filepath.Join(ginkgo.GinkgoT().TempDir(), "subject.json")
	})

	ginkgo.It("is a baseline for a newly armed subject with no stored digest", func() {
		gomega.Expect(runner.baselineTick(cfg, statePath)).To(gomega.BeTrue())
	})

	ginkgo.It("is a baseline for a newly armed subject whose digest is stale", func() {
		// Ticked long ago, armed again now: the old digest would read as a change
		// straight after the round that armed it.
		age(24 * time.Hour)

		gomega.Expect(runner.baselineTick(cfg, statePath)).To(gomega.BeTrue())
	})

	ginkgo.It("is not a baseline when the digest is fresh — the daemon restarted", func() {
		// The previous pass is unknown only because the process is new. The
		// subject was ticked one interval ago, so a change now is a real one.
		age(15 * time.Minute)

		gomega.Expect(runner.baselineTick(cfg, statePath)).To(gomega.BeFalse())
	})

	ginkgo.It("is never a baseline for a subject the previous pass already derived", func() {
		cfg.newlyArmed = false

		gomega.Expect(runner.baselineTick(cfg, statePath)).To(gomega.BeFalse())
		age(24 * time.Hour)
		gomega.Expect(runner.baselineTick(cfg, statePath)).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("passConfigs marks a subject newly armed once", func() {
	ginkgo.It("marks it on the pass that first derives it and not on the next", func() {
		fixture := newArmedFixture()
		fixture.register(armedLiveSession, "Parity Goal", "goal", "vault")
		fixture.arm("goal--parity-goal", armedLiveSession)
		cfg := fixture.cfg
		cfg.Logf = func(string, ...any) {}
		runner := &TickRunner{Base: cfg, Logf: cfg.Logf}

		first := runner.passConfigs(context.Background())
		second := runner.passConfigs(context.Background())

		gomega.Expect(first).To(gomega.HaveLen(1))
		gomega.Expect(first[0].newlyArmed).To(gomega.BeTrue())
		gomega.Expect(second).To(gomega.HaveLen(1))
		gomega.Expect(second[0].newlyArmed).To(gomega.BeFalse())
	})

	ginkgo.It("marks it again after a pass in which it was not armed", func() {
		fixture := newArmedFixture()
		vault := fixture.goalPageIn("running: true\n")
		fixture.register(armedLiveSession, "Parity Goal", "goal", vault)
		fixture.arm("goal--parity-goal", armedLiveSession)
		cfg := fixture.cfg
		cfg.Logf = func(string, ...any) {}
		runner := &TickRunner{Base: cfg, Logf: cfg.Logf}

		runner.passConfigs(context.Background())
		writeGoalPage(cfg.Vault, "running: false\n")
		gomega.Expect(runner.passConfigs(context.Background())).To(gomega.BeEmpty())
		writeGoalPage(cfg.Vault, "running: true\n")
		third := runner.passConfigs(context.Background())

		gomega.Expect(third).To(gomega.HaveLen(1))
		gomega.Expect(third[0].newlyArmed).To(gomega.BeTrue())
	})
})
