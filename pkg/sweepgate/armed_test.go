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
	fixture := &armedFixture{cfg: Config{
		Vault:            filepath.Join("..", "..", "testdata", "sweepgate", "vault"),
		StateDir:         filepath.Join(dir, "state"),
		WorkerManagerDir: filepath.Join(dir, "worker-manager"),
		RegistryDir:      filepath.Join(dir, "sessions"),
		Armed:            true,
	}}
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

// resolve records that a session resolved the subject on a branch — the
// worker-manager registration, which is where the subject's name lives.
func (f *armedFixture) resolve(session, subject, branch string) {
	f.write(f.cfg.WorkerManagerDir, session+".json",
		fmt.Sprintf(`{"subject":%q,"branch":%q,"vault":"fixture"}`, subject, branch))
}

// arm writes the `.session` marker `manager-liveness.py --arm` writes.
func (f *armedFixture) arm(key, session string) {
	f.write(f.cfg.StateDir, key+".session", session+"\n")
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
		fixture.resolve(armedLiveSession, "Parity Goal", "goal")
		fixture.arm("goal--parity-goal", armedLiveSession)

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.Equal([]string{"Parity Goal"}))
		gomega.Expect(withheld).To(gomega.BeEmpty())
	})

	ginkgo.It("lists a goal and a topic the same way", func() {
		fixture.resolve(armedLiveSession, "Parity Goal", "goal")
		fixture.arm("goal--parity-goal", armedLiveSession)
		fixture.resolve(armedDeadSession, "Parity Topic", "topic")
		fixture.arm("topic--parity-topic", armedLiveSession)

		subjects, _ := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.Equal([]string{"Parity Goal", "Parity Topic"}))
	})

	ginkgo.It("takes the name from any record and liveness from the arm marker", func() {
		// The session that resolved the subject is gone; the one that armed it is
		// live. The name is the durable fact, the marker is the arm.
		fixture.resolve(armedDeadSession, "Parity Goal", "goal")
		fixture.arm("goal--parity-goal", armedLiveSession)

		subjects, _ := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.Equal([]string{"Parity Goal"}))
	})

	ginkgo.It("omits a subject a session resolved but never armed", func() {
		fixture.resolve(armedLiveSession, "Parity Goal", "goal")

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.BeEmpty())
	})

	ginkgo.It("omits a subject whose arming session is not live", func() {
		fixture.resolve(armedDeadSession, "Parity Goal", "goal")
		fixture.arm("goal--parity-goal", armedDeadSession)

		subjects, _ := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
	})

	ginkgo.It("omits a session the registry lists with no running pid", func() {
		fixture.write(fixture.cfg.RegistryDir, "dead.json",
			fmt.Sprintf(`{"sessionId":%q,"pid":0,"status":"idle"}`, armedDeadSession))
		fixture.resolve(armedDeadSession, "Parity Goal", "goal")
		fixture.arm("goal--parity-goal", armedDeadSession)

		subjects, _ := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
	})

	ginkgo.It("omits a stood-down subject even while its session is live", func() {
		fixture.resolve(armedLiveSession, "Parity Goal", "goal")
		fixture.arm("goal--parity-goal", armedLiveSession)
		fixture.write(fixture.cfg.StateDir, "goal--parity-goal.stopped", "")

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.BeEmpty())
	})

	ginkgo.It("keeps a sleeping subject, which the wake guard refuses on its own", func() {
		fixture.resolve(armedLiveSession, "Parity Goal", "goal")
		fixture.arm("goal--parity-goal", armedLiveSession)
		fixture.write(fixture.cfg.StateDir, "goal--parity-goal.sleeping", "2020-01-01T00:00:00Z")

		subjects, _ := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.Equal([]string{"Parity Goal"}))
	})

	ginkgo.It("withholds and names an armed subject with no page in this vault", func() {
		fixture.resolve(armedLiveSession, "Goal Of Another Vault", "goal")
		fixture.arm("goal--goal-of-another-vault", armedLiveSession)

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.ConsistOf(
			"Goal Of Another Vault (no goal page in this vault)"))
	})

	ginkgo.It("withholds a subject armed on a branch its page is not", func() {
		// `Parity Topic` is a topic page; an arm recorded as `goal` names no goal.
		fixture.resolve(armedLiveSession, "Parity Topic", "goal")
		fixture.arm("goal--parity-topic", armedLiveSession)

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.HaveLen(1))
	})

	ginkgo.It("ignores the fleet and task tiers, a traversal and a malformed record", func() {
		fixture.resolve(armedLiveSession, "Fleet Manager", "fleet")
		fixture.arm("fleet--fleet-manager", armedLiveSession)
		fixture.write(fixture.cfg.WorkerManagerDir, "task.json",
			`{"subject":"Parity Goal","branch":"task"}`)
		fixture.write(fixture.cfg.WorkerManagerDir, "evil.json",
			`{"subject":"../../etc/passwd","branch":"goal"}`)
		fixture.write(fixture.cfg.WorkerManagerDir, "broken.json", `{not json`)

		subjects, withheld := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
		gomega.Expect(withheld).To(gomega.BeEmpty())
	})

	ginkgo.It("reads an unreadable registry as nothing armed", func() {
		fixture.resolve(armedLiveSession, "Parity Goal", "goal")
		fixture.arm("goal--parity-goal", armedLiveSession)
		fixture.cfg.RegistryDir = filepath.Join(fixture.cfg.RegistryDir, "missing")

		subjects, _ := ArmedSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.BeEmpty())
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
		fixture.resolve(armedLiveSession, "Parity Goal", "goal")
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

	ginkgo.It("answers the configured list alone when armed subjects are off", func() {
		fixture.cfg.Subjects = []string{"Parity Topic"}
		fixture.cfg.Armed = false

		subjects, _ := TickSubjects(ctx, fixture.cfg)

		gomega.Expect(subjects).To(gomega.Equal([]string{"Parity Topic"}))
	})
})

var _ = ginkgo.Describe("the runner ticks an armed goal no list configures", func() {
	ginkgo.It("writes the goal's tick file and logs the enumeration", func() {
		fixture := newArmedFixture()
		fixture.resolve(armedLiveSession, "Parity Goal", "goal")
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

		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			ginkgo.Fail("runner did not stop after cancel")
		}
	})

	ginkgo.It("ticks nothing extra, and logs nothing, when armed subjects are off", func() {
		fixture := newArmedFixture()
		fixture.resolve(armedLiveSession, "Parity Goal", "goal")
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
