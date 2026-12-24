// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package answertier_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/answertier"
	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/fleetsessions"
)

func TestAnswerTier(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Answer Tier Suite")
}

// fakeLister serves vault-api rows from a map, keyed by kind ("goal"/"topic").
type fakeLister struct {
	rows map[string][]pkg.VaultAPIRow
}

func (f fakeLister) ListAll(_ context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	return f.rows[kind], nil
}

// fixture bundles the committed testdata vault and the injected readers built
// around it.
type fixture struct {
	vault string
}

func newFixture() *fixture {
	vault, err := filepath.Abs(filepath.Join("testdata", "vault"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return &fixture{vault: vault}
}

// probes builds ownership probes over the fixture vault. absent marks session ids
// whose liveness verdict is ABSENT; unreadableLoops marks subjects whose loop state
// cannot be read.
func (f *fixture) probes(absent, unreadableLoops map[string]bool) pkg.OwnershipProbes {
	return pkg.OwnershipProbes{
		SessionVerdict: func(_ context.Context, sid string) (string, error) {
			if absent[sid] {
				return pkg.SessionVerdictAbsent, nil
			}
			return pkg.SessionVerdictLive, nil
		},
		LoopState: func(_ context.Context, subject, branch, vault string) (string, string, error) {
			if unreadableLoops[subject] {
				return pkg.LoopStateUnreadable, "", nil
			}
			return pkg.LoopStateOK, "", nil
		},
		Registration: func(sid string) (string, string, string) {
			return "", "", "no manager registration"
		},
		PageLister: fakeLister{rows: map[string][]pkg.VaultAPIRow{
			"goal": {
				{Vault: "vault", Path: "24 Goals/Goal One.md", SessionID: "goal-mgr"},
				{Vault: "vault", Path: "24 Goals/Goal Two.md", SessionID: "goal2-mgr"},
			},
			"topic": {
				{Vault: "vault", Path: "23 Topics/Topic One.md", SessionID: "topic-mgr"},
				{Vault: "vault", Path: "23 Topics/Topic Two.md", SessionID: "topic2-mgr"},
			},
		}},
	}
}

// taskIndex maps fixture session ids to their fixture task pages.
func (f *fixture) taskIndex(context.Context) fleetsessions.Index {
	meta := map[string]fleetsessions.TaskMeta{}
	add := func(sid, title string) {
		meta[sid] = fleetsessions.TaskMeta{
			Title: title,
			Path:  filepath.Join(f.vault, "25 Tasks", title+".md"),
		}
	}
	add("w-task", "Task One")
	add("w-managed-topic", "Task Managed")
	add("w-managed-goal", "Task Three")
	add("w-goal-chain", "Task Four")
	add("w-direct-topic", "Task Direct")
	add("w-dangling", "Task Dangling")
	return fleetsessions.Index{Titles: map[string][]string{}, Meta: meta}
}

// inputs builds the injected resolve inputs; ledger and liveness default to
// "unreadable"/empty, which falls to fleet.
func (f *fixture) inputs(probes pkg.OwnershipProbes) answertier.Inputs {
	return answertier.Inputs{
		TaskIndex: f.taskIndex,
		Roots:     []string{f.vault},
		IndexFor: func(ctx context.Context, vault string) *fleetboard.VaultIndex {
			return fleetboard.VaultIndexFromVaultAPI(
				ctx, newFixtureVaultIndexReader(f.vault),
				fixtureVaultLister{path: f.vault}, []string{vault},
			)
		},
		Ledger:   func(context.Context) pkg.SpawnLedger { return nil },
		Liveness: func(context.Context) map[string]bool { return nil },
		Probes:   probes,
	}
}

// fleetRegistry is a readable registry holding the Fleet Manager and the fixture's
// managers.
func fleetRegistry() fleetboard.Registry {
	return fleetboard.Registry{
		"fleet-mgr":   {Name: "Fleet Manager"},
		"goal-mgr":    {Name: "Goal One Goal Manager"},
		"goal2-mgr":   {Name: "Goal Two Goal Manager"},
		"topic-mgr":   {Name: "Topic One Topic Manager"},
		"topic2-mgr":  {Name: "Topic Two Topic Manager"},
		"spawner-mgr": {Name: "Spawner Manager"},
	}
}

// runMain invokes Main with captured streams and decodes its JSON line.
func runMain(
	argv []string,
	registry func() (fleetboard.Registry, bool),
	inputs answertier.Inputs,
) (int, answertier.Verdict, string, string) {
	var stdout, stderr bytes.Buffer
	code := answertier.Main(argv, answertier.MainDeps{
		Stdout:   &stdout,
		Stderr:   &stderr,
		Context:  context.Background(),
		Registry: registry,
		Inputs:   inputs,
	})
	var verdict answertier.Verdict
	if strings.TrimSpace(stdout.String()) != "" {
		gomega.Expect(json.Unmarshal(stdout.Bytes(), &verdict)).To(gomega.Succeed())
	}
	return code, verdict, stdout.String(), stderr.String()
}

func readable(reg fleetboard.Registry) func() (fleetboard.Registry, bool) {
	return func() (fleetboard.Registry, bool) { return reg, true }
}

var _ = ginkgo.Describe("Main", func() {
	var f *fixture

	ginkgo.BeforeEach(func() {
		f = newFixture()
	})

	ginkgo.It("exits 0 when the answerer is the expected goal manager", func() {
		code, verdict, stdout, _ := runMain(
			[]string{"--worker", "w-task", "--answerer", "goal-mgr"},
			readable(fleetRegistry()),
			f.inputs(f.probes(nil, nil)),
		)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(verdict.Allowed).To(gomega.BeTrue())
		gomega.Expect(verdict.Expected).To(gomega.Equal("goal-mgr"))
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierGoal))
		gomega.Expect(verdict.Answerer).To(gomega.Equal("goal-mgr"))
		gomega.Expect(verdict.Reason).To(gomega.Equal("the goal manager owns 'Task One'"))
		gomega.Expect(stdout).To(gomega.Equal(
			"{\"allowed\": true, \"expected\": \"goal-mgr\", \"tier\": \"goal\", " +
				"\"answerer\": \"goal-mgr\", \"reason\": \"the goal manager owns 'Task One'\"}\n"))
	})

	ginkgo.It("accepts --flag=value spellings", func() {
		code, verdict, _, _ := runMain(
			[]string{"--worker=w-task", "--answerer=goal-mgr"},
			readable(fleetRegistry()),
			f.inputs(f.probes(nil, nil)),
		)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(verdict.Allowed).To(gomega.BeTrue())
	})

	ginkgo.It("answers cannot-tell when the vault index is unreadable", func() {
		inputs := f.inputs(f.probes(nil, nil))
		inputs.IndexFor = func(context.Context, string) *fleetboard.VaultIndex { return nil }
		code, verdict, _, _ := runMain(
			[]string{"--worker", "w-task", "--answerer", "goal-mgr"},
			readable(fleetRegistry()),
			inputs,
		)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(verdict.Allowed).To(gomega.BeFalse())
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierCannotTell),
			"an unreadable index must not fold into the fleet rung")
	})

	ginkgo.It("exits 1 when the answerer is not the expected tier", func() {
		code, verdict, _, _ := runMain(
			[]string{"--worker", "w-task", "--answerer", "fleet-mgr"},
			readable(fleetRegistry()),
			f.inputs(f.probes(nil, nil)),
		)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(verdict.Allowed).To(gomega.BeFalse())
		gomega.Expect(verdict.Expected).To(gomega.Equal("goal-mgr"))
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierGoal))
		gomega.Expect(verdict.Answerer).To(gomega.Equal("fleet-mgr"))
	})

	ginkgo.It("exits 2 on an empty --worker", func() {
		code, _, _, stderr := runMain(
			[]string{"--worker", "", "--answerer", "goal-mgr"},
			readable(fleetRegistry()),
			f.inputs(f.probes(nil, nil)),
		)
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("must be non-empty"))
	})

	ginkgo.It("exits 2 on a whitespace-only --answerer", func() {
		code, _, _, stderr := runMain(
			[]string{"--worker", "w-task", "--answerer", "   "},
			readable(fleetRegistry()),
			f.inputs(f.probes(nil, nil)),
		)
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("must be non-empty"))
	})

	ginkgo.It("exits 2 when a required flag is missing", func() {
		code, _, _, stderr := runMain(
			[]string{"--worker", "w-task"},
			readable(fleetRegistry()),
			f.inputs(f.probes(nil, nil)),
		)
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("--answerer"))
	})

	ginkgo.It("exits 2 on an unknown argument", func() {
		code, _, _, stderr := runMain(
			[]string{"--worker", "w-task", "--answerer", "goal-mgr", "--bogus"},
			readable(fleetRegistry()),
			f.inputs(f.probes(nil, nil)),
		)
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("unrecognized arguments"))
	})

	ginkgo.It("reports cannot-tell and exits 1 when the registry is unreadable", func() {
		code, verdict, _, _ := runMain(
			[]string{"--worker", "w-task", "--answerer", "goal-mgr"},
			func() (fleetboard.Registry, bool) { return nil, false },
			f.inputs(f.probes(nil, nil)),
		)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(verdict.Allowed).To(gomega.BeFalse())
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierCannotTell))
		gomega.Expect(verdict.Expected).To(gomega.BeEmpty())
		gomega.Expect(verdict.Answerer).To(gomega.Equal("goal-mgr"))
		gomega.Expect(verdict.Reason).To(gomega.Equal("the session registry could not be read"))
	})

	ginkgo.It("resolves the spawner tier when a worker with no task file has a live spawner", func() {
		inputs := f.inputs(f.probes(nil, nil))
		inputs.Ledger = func(context.Context) pkg.SpawnLedger {
			return pkg.SpawnLedger{
				"w-spawned": {"spawner_session_id": "spawner-mgr"},
			}
		}
		inputs.Liveness = func(context.Context) map[string]bool { return map[string]bool{"spawner-mgr": true} }

		code, verdict, _, _ := runMain(
			[]string{"--worker", "w-spawned", "--answerer", "spawner-mgr"},
			readable(fleetRegistry()),
			inputs,
		)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(verdict.Allowed).To(gomega.BeTrue())
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierSpawner))
		gomega.Expect(verdict.Expected).To(gomega.Equal("spawner-mgr"))
		gomega.Expect(verdict.Reason).To(gomega.ContainSubstring("spawn ledger names spawner-mgr"))
	})

	ginkgo.It("falls to fleet when the spawner is not alive", func() {
		inputs := f.inputs(f.probes(nil, nil))
		inputs.Ledger = func(context.Context) pkg.SpawnLedger {
			return pkg.SpawnLedger{
				"w-spawned": {"parent_session": "spawner-mgr"},
			}
		}
		inputs.Liveness = func(context.Context) map[string]bool { return map[string]bool{"spawner-mgr": false} }

		code, verdict, _, _ := runMain(
			[]string{"--worker", "w-spawned", "--answerer", "spawner-mgr"},
			readable(fleetRegistry()),
			inputs,
		)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierFleet))
		gomega.Expect(verdict.Expected).To(gomega.Equal("fleet-mgr"))
	})

	ginkgo.It("resolves fleet when a worker with no task file has no spawner and a fleet manager exists", func() {
		code, verdict, _, _ := runMain(
			[]string{"--worker", "w-spawned", "--answerer", "fleet-mgr"},
			readable(fleetRegistry()),
			f.inputs(f.probes(nil, nil)),
		)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(verdict.Allowed).To(gomega.BeTrue())
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierFleet))
		gomega.Expect(verdict.Expected).To(gomega.Equal("fleet-mgr"))
		gomega.Expect(verdict.Reason).To(gomega.Equal(
			"the worker has no task file, so no goal or topic owns it"))
	})

	ginkgo.It("reports cannot-tell when a worker with no task file has no spawner and no fleet manager", func() {
		code, verdict, _, _ := runMain(
			[]string{"--worker", "w-spawned", "--answerer", "fleet-mgr"},
			readable(fleetboard.Registry{}),
			f.inputs(f.probes(nil, nil)),
		)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierCannotTell))
		gomega.Expect(verdict.Expected).To(gomega.BeEmpty())
		gomega.Expect(verdict.Reason).To(gomega.Equal(
			"the worker has no task file and no Fleet Manager is registered"))
	})

	ginkgo.It("resolves a topic-valued managed_by before the goal chain", func() {
		code, verdict, _, _ := runMain(
			[]string{"--worker", "w-managed-topic", "--answerer", "topic2-mgr"},
			readable(fleetRegistry()),
			f.inputs(f.probes(nil, nil)),
		)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierTopic))
		gomega.Expect(verdict.Expected).To(gomega.Equal("topic2-mgr"))
		gomega.Expect(verdict.Reason).To(gomega.ContainSubstring("via managed_by"))
	})

	ginkgo.It("resolves a goal-valued managed_by before the goal chain", func() {
		code, verdict, _, _ := runMain(
			[]string{"--worker", "w-managed-goal", "--answerer", "goal2-mgr"},
			readable(fleetRegistry()),
			f.inputs(f.probes(nil, nil)),
		)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierGoal))
		gomega.Expect(verdict.Expected).To(gomega.Equal("goal2-mgr"))
		gomega.Expect(verdict.Reason).To(gomega.ContainSubstring("via managed_by"))
	})

	ginkgo.It("reports cannot-tell when managed_by resolves to an undecidable rung", func() {
		code, verdict, _, _ := runMain(
			[]string{"--worker", "w-managed-topic", "--answerer", "topic2-mgr"},
			readable(fleetRegistry()),
			f.inputs(f.probes(nil, map[string]bool{"Topic Two": true})),
		)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(verdict.Allowed).To(gomega.BeFalse())
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierCannotTell))
		gomega.Expect(verdict.Expected).To(gomega.BeEmpty())
		gomega.Expect(verdict.Reason).To(gomega.ContainSubstring("the managed_by topic rung is undecidable"))
		gomega.Expect(verdict.Reason).To(gomega.ContainSubstring("loop-unreadable"))
	})

	ginkgo.It("falls through to the goal chain when managed_by names no page", func() {
		code, verdict, _, _ := runMain(
			[]string{"--worker", "w-dangling", "--answerer", "goal-mgr"},
			readable(fleetRegistry()),
			f.inputs(f.probes(nil, nil)),
		)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(verdict.Allowed).To(gomega.BeTrue())
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierGoal))
		gomega.Expect(verdict.Expected).To(gomega.Equal("goal-mgr"))
		gomega.Expect(verdict.Reason).To(gomega.Equal("the goal manager owns 'Task Dangling'"))
	})

	ginkgo.It("never lets the spawn ledger override a worker with an indexed task file", func() {
		inputs := f.inputs(f.probes(nil, nil))
		inputs.Ledger = func(context.Context) pkg.SpawnLedger {
			return pkg.SpawnLedger{
				"w-task": {"spawner_session_id": "spawner-mgr"},
			}
		}
		inputs.Liveness = func(context.Context) map[string]bool { return map[string]bool{"spawner-mgr": true} }

		code, verdict, _, _ := runMain(
			[]string{"--worker", "w-task", "--answerer", "goal-mgr"},
			readable(fleetRegistry()),
			inputs,
		)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(verdict.Allowed).To(gomega.BeTrue())
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierGoal))
		gomega.Expect(verdict.Expected).To(gomega.Equal("goal-mgr"))
	})

	ginkgo.It("reports cannot-tell when the probe context expires during the ledger read", func() {
		// A ledger read cut short by the probe deadline is a READ FAILURE, not an
		// empty ledger: falling through to fleet here would hand the park to the
		// Fleet Manager over a live goal manager and refuse the legitimate answerer.
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		inputs := f.inputs(f.probes(nil, nil))
		inputs.Ledger = func(context.Context) pkg.SpawnLedger {
			cancel()
			return nil
		}

		verdict, code := answertier.VerdictOf(ctx, "w-spawned", "fleet-mgr", fleetRegistry(), inputs)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierCannotTell))
		gomega.Expect(verdict.Expected).To(gomega.BeEmpty())
		gomega.Expect(verdict.Reason).To(gomega.ContainSubstring("cut short"))
	})

	ginkgo.It("reports cannot-tell when the probe context is already expired", func() {
		// An expired probe must not resolve from partial state: a confident tier
		// would be read as a mismatch and refuse the legitimate answerer.
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		verdict, code := answertier.VerdictOf(ctx, "w-task", "fleet-mgr", fleetRegistry(), f.inputs(f.probes(nil, nil)))
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierCannotTell))
		gomega.Expect(verdict.Expected).To(gomega.BeEmpty())
		gomega.Expect(verdict.Reason).To(gomega.ContainSubstring("cut short"))
	})

	ginkgo.It("walks the goal chain to the declaring topic when the goal manager is gone", func() {
		code, verdict, _, _ := runMain(
			[]string{"--worker", "w-goal-chain", "--answerer", "topic-mgr"},
			readable(fleetRegistry()),
			f.inputs(f.probes(map[string]bool{"goal2-mgr": true}, nil)),
		)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierTopic))
		gomega.Expect(verdict.Expected).To(gomega.Equal("topic-mgr"))
		gomega.Expect(verdict.Reason).To(gomega.Equal("the topic manager owns 'Task Four'"))
	})

	ginkgo.It("resolves the task's own topic when the task declares no goal", func() {
		code, verdict, _, _ := runMain(
			[]string{"--worker", "w-direct-topic", "--answerer", "topic-mgr"},
			readable(fleetRegistry()),
			f.inputs(f.probes(nil, nil)),
		)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierTopic))
		gomega.Expect(verdict.Expected).To(gomega.Equal("topic-mgr"))
	})

	ginkgo.It("never folds a cannot-tell rung into fleet", func() {
		code, verdict, _, _ := runMain(
			[]string{"--worker", "w-task", "--answerer", "fleet-mgr"},
			readable(fleetRegistry()),
			f.inputs(f.probes(nil, map[string]bool{"Goal One": true})),
		)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierCannotTell))
		gomega.Expect(verdict.Tier).NotTo(gomega.Equal(answertier.TierFleet))
		gomega.Expect(verdict.Expected).To(gomega.BeEmpty())
		gomega.Expect(verdict.Reason).To(gomega.ContainSubstring("loop-unreadable"))
	})

	ginkgo.It("reports cannot-tell when the task file is outside every vault", func() {
		inputs := f.inputs(f.probes(nil, nil))
		inputs.TaskIndex = func(context.Context) fleetsessions.Index {
			return fleetsessions.Index{
				Titles: map[string][]string{},
				Meta: map[string]fleetsessions.TaskMeta{
					"w-outside": {Title: "Task One", Path: "/elsewhere/Task One.md"},
				},
			}
		}
		code, verdict, _, _ := runMain(
			[]string{"--worker", "w-outside", "--answerer", "fleet-mgr"},
			readable(fleetRegistry()),
			inputs,
		)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierCannotTell))
		gomega.Expect(verdict.Reason).To(gomega.Equal("the worker's task file is outside every vault"))
	})
})

var _ = ginkgo.Describe("Python parity", func() {
	type parityCase struct {
		Worker   string             `json:"worker"`
		Answerer string             `json:"answerer"`
		Code     int                `json:"code"`
		Verdict  answertier.Verdict `json:"verdict"`
	}

	ginkgo.It("matches every recorded Python verdict on the fixture vault", func() {
		body, err := os.ReadFile(filepath.Join("testdata", "python_parity.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var cases []parityCase
		gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
		gomega.Expect(cases).NotTo(gomega.BeEmpty())

		f := newFixture()
		probes := f.probes(nil, nil)
		probes.SessionVerdict = func(context.Context, string) (string, error) {
			return pkg.SessionVerdictAbsent, nil
		}
		inputs := f.inputs(probes)
		inputs.TaskIndex = func(context.Context) fleetsessions.Index {
			meta := map[string]fleetsessions.TaskMeta{}
			add := func(sid, title string) {
				meta[sid] = fleetsessions.TaskMeta{
					Title: title,
					Path:  filepath.Join(f.vault, "25 Tasks", title+".md"),
				}
			}
			add("w-one-goal", "Task One")
			add("w-one-wrong", "Task One")
			add("w-managed-topic", "Task Managed")
			add("w-direct", "Task Direct")
			return fleetsessions.Index{Titles: map[string][]string{}, Meta: meta}
		}
		registry := fleetboard.Registry{"fleet": {Name: "Fleet Manager"}}

		for _, c := range cases {
			got, code := answertier.VerdictOf(
				context.Background(), c.Worker, c.Answerer, registry, inputs)
			gomega.Expect(code).To(gomega.Equal(c.Code), c.Worker+": code")
			gomega.Expect(got).To(gomega.Equal(c.Verdict), c.Worker+": verdict")
		}
	})

	ginkgo.It("matches the held-out Python golden (w-five on Task Five)", func() {
		body, err := os.ReadFile(filepath.Join("testdata", "held_out.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var cases []parityCase
		gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
		gomega.Expect(cases).NotTo(gomega.BeEmpty())

		f := newFixture()
		probes := f.probes(nil, nil)
		probes.SessionVerdict = func(context.Context, string) (string, error) {
			return pkg.SessionVerdictAbsent, nil
		}
		inputs := f.inputs(probes)
		inputs.TaskIndex = func(context.Context) fleetsessions.Index {
			return fleetsessions.Index{
				Titles: map[string][]string{},
				Meta: map[string]fleetsessions.TaskMeta{
					"w-five": {
						Title: "Task Five",
						Path:  filepath.Join(f.vault, "25 Tasks", "Task Five.md"),
					},
				},
			}
		}
		registry := fleetboard.Registry{"fleet": {Name: "Fleet Manager"}}

		for _, c := range cases {
			got, code := answertier.VerdictOf(
				context.Background(), c.Worker, c.Answerer, registry, inputs)
			gomega.Expect(code).To(gomega.Equal(c.Code), c.Worker+": code")
			gomega.Expect(got).To(gomega.Equal(c.Verdict), c.Worker+": verdict")
		}
	})
})

var _ = ginkgo.Describe("pure helpers", func() {
	ginkgo.Describe("VaultRootFor", func() {
		ginkgo.It("returns the deepest root the path sits under", func() {
			gomega.Expect(answertier.VaultRootFor(
				"/a/vault/sub/x.md", []string{"/a/vault", "/a/vault/sub"},
			)).To(gomega.Equal("/a/vault/sub"))
			gomega.Expect(answertier.VaultRootFor(
				"/a/vault/x.md", []string{"/a/vault", "/a/vault/sub"},
			)).To(gomega.Equal("/a/vault"))
		})

		ginkgo.It("returns empty when the path is outside every root", func() {
			gomega.Expect(answertier.VaultRootFor(
				"/b/x.md", []string{"/a/vault"},
			)).To(gomega.BeEmpty())
			// A sibling prefix without the separator is not inside the root.
			gomega.Expect(answertier.VaultRootFor(
				"/a/vault-other/x.md", []string{"/a/vault"},
			)).To(gomega.BeEmpty())
		})
	})

	ginkgo.Describe("SpawnerSession", func() {
		ginkgo.It("returns the live spawner from either ledger spelling", func() {
			ledger := pkg.SpawnLedger{
				"w1": {"spawner_session_id": "spawner-mgr"},
				"w2": {"parent_session": "spawner-mgr"},
			}
			live := map[string]bool{"spawner-mgr": true}
			gomega.Expect(answertier.SpawnerSession("w1", live, ledger)).To(gomega.Equal("spawner-mgr"))
			gomega.Expect(answertier.SpawnerSession("w2", live, ledger)).To(gomega.Equal("spawner-mgr"))
		})

		ginkgo.It("returns empty for an unreadable, empty, or rowless ledger", func() {
			live := map[string]bool{"spawner-mgr": true}
			gomega.Expect(answertier.SpawnerSession("w1", live, nil)).To(gomega.BeEmpty())
			gomega.Expect(answertier.SpawnerSession("w1", live, pkg.SpawnLedger{})).To(gomega.BeEmpty())
			gomega.Expect(answertier.SpawnerSession("w1", live, pkg.SpawnLedger{
				"w2": {"spawner_session_id": "spawner-mgr"},
			})).To(gomega.BeEmpty())
		})

		ginkgo.It("returns empty when the spawner is dead or unknown", func() {
			ledger := pkg.SpawnLedger{"w1": {"spawner_session_id": "spawner-mgr"}}
			gomega.Expect(answertier.SpawnerSession(
				"w1", map[string]bool{"spawner-mgr": false}, ledger,
			)).To(gomega.BeEmpty())
			gomega.Expect(answertier.SpawnerSession("w1", nil, ledger)).To(gomega.BeEmpty())
		})
	})

	ginkgo.Describe("FleetManagerSession", func() {
		ginkgo.It("finds the session whose trimmed name is the Fleet Manager", func() {
			registry := fleetboard.Registry{
				"a": {Name: "Some Manager"},
				"b": {Name: "  Fleet Manager  "},
			}
			gomega.Expect(answertier.FleetManagerSession(registry)).To(gomega.Equal("b"))
		})

		ginkgo.It("returns empty when no Fleet Manager is registered", func() {
			gomega.Expect(answertier.FleetManagerSession(fleetboard.Registry{
				"a": {Name: "Some Manager"},
			})).To(gomega.BeEmpty())
			gomega.Expect(answertier.FleetManagerSession(nil)).To(gomega.BeEmpty())
		})
	})

	ginkgo.Describe("fixture vault", func() {
		ginkgo.It("builds the vault index from the committed testdata vault", func() {
			f := newFixture()
			index := fleetboard.VaultIndexFromVaultAPI(
				context.Background(), newFixtureVaultIndexReader(f.vault),
				fixtureVaultLister{path: f.vault}, []string{f.vault},
			)
			gomega.Expect(index.GoalsOf("Task One")).To(gomega.Equal([]string{"Goal One"}))
			managedBy, ok := index.ManagedByOf("Task Managed")
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(managedBy).To(gomega.Equal("Topic Two"))
			gomega.Expect(index.TopicsOfTask("Task Direct")).To(gomega.Equal([]string{"Topic One"}))
		})
	})
})

// fixtureVaultLister answers the one configured vault the fixture stands for.
type fixtureVaultLister struct{ path string }

func (l fixtureVaultLister) List(context.Context) ([]pkg.Vault, error) {
	return []pkg.Vault{{Name: "vault", Path: l.path}}, nil
}

// fixtureVaultIndexReader serves a fixture vault's pages as the vault-api rows
// the index build reads (test-only frontmatter parse: production reads vault-api).
type fixtureVaultIndexReader struct {
	rows    map[string][]pkg.VaultAPIRow
	members map[string][]string
}

func newFixtureVaultIndexReader(root string) fixtureVaultIndexReader {
	out := fixtureVaultIndexReader{
		rows:    map[string][]pkg.VaultAPIRow{},
		members: map[string][]string{},
	}
	read := func(kind, dir string, each func(name, text string)) {
		entries, err := os.ReadDir(filepath.Join(root, dir))
		if err != nil {
			return
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
				continue
			}
			raw, readErr := os.ReadFile(filepath.Join(root, dir, entry.Name()))
			if readErr != nil {
				continue
			}
			each(strings.TrimSuffix(entry.Name(), ".md"), string(raw))
		}
	}
	read("task", "25 Tasks", func(name, text string) {
		row := pkg.VaultAPIRow{Vault: "vault", Title: name, Path: "25 Tasks/" + name + ".md"}
		row.Goals = fixtureListField(text, "goals")
		row.ManagedBy = fixtureFirstField(text, "managed_by")
		out.rows["task"] = append(out.rows["task"], row)
	})
	read("goal", "24 Goals", func(name, _ string) {
		out.rows["goal"] = append(out.rows["goal"], pkg.VaultAPIRow{
			Vault: "vault", Title: name, Path: "24 Goals/" + name + ".md",
		})
	})
	read("topic", "23 Topics", func(name, text string) {
		out.rows["topic"] = append(out.rows["topic"], pkg.VaultAPIRow{
			Vault: "vault", Title: name, Path: "23 Topics/" + name + ".md", ID: name,
		})
		out.members[name] = fixtureGoalsSectionMembers(text)
	})
	return out
}

func (r fixtureVaultIndexReader) ListAll(_ context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	return r.rows[kind], nil
}

func (r fixtureVaultIndexReader) Page(_ context.Context, kind, id, _ string) (pkg.VaultAPIPage, error) {
	return pkg.VaultAPIPage{Members: r.members[id]}, nil
}

// fixtureFirstField reads one frontmatter key's scalar value, or the first
// entry of its one-item list shape (the shape vault-api projects to a string).
func fixtureFirstField(text, key string) string {
	if values := fixtureListField(text, key); len(values) > 0 {
		return values[0]
	}
	for _, line := range strings.Split(text, "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), key+":"); ok {
			return strings.Trim(strings.TrimSpace(rest), `"'`)
		}
	}
	return ""
}

// fixtureListField reads a block or inline list frontmatter key.
func fixtureListField(text, key string) []string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if !strings.HasPrefix(line, key+":") {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(line, key+":"))
		if rest != "" {
			var out []string
			for _, part := range strings.Split(strings.Trim(rest, "[]"), ",") {
				if item := strings.Trim(strings.TrimSpace(part), `"'`); item != "" {
					out = append(out, item)
				}
			}
			return out
		}
		var out []string
		for _, next := range lines[i+1:] {
			if !strings.HasPrefix(next, " ") && !strings.HasPrefix(next, "\t") {
				break
			}
			item := strings.TrimSpace(next)
			if strings.HasPrefix(item, "- ") {
				out = append(out, strings.Trim(strings.TrimSpace(strings.TrimPrefix(item, "- ")), `"'`))
			}
		}
		return out
	}
	return nil
}

// fixtureGoalsSectionMembers reads a topic page's `## Goals` wikilink members.
func fixtureGoalsSectionMembers(text string) []string {
	var out []string
	inside := false
	re := regexp.MustCompile(`\[\[([^\]|#]+)`)
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "#") {
			inside = strings.TrimSpace(strings.TrimLeft(strings.ToLower(line), "#")) == "goals"
			continue
		}
		if !inside {
			continue
		}
		if match := re.FindStringSubmatch(line); match != nil {
			out = append(out, match[1])
		}
	}
	return out
}

var _ = ginkgo.Describe("Resolve: TaskOf replaces the whole-index lookup", func() {
	var f *fixture

	ginkgo.BeforeEach(func() {
		f = newFixture()
	})

	ginkgo.It("resolves from TaskOf without building the task index", func() {
		indexCalls := 0
		inputs := f.inputs(f.probes(nil, nil))
		inputs.TaskIndex = func(context.Context) fleetsessions.Index {
			indexCalls++
			return fleetsessions.Index{Titles: map[string][]string{}, Meta: map[string]fleetsessions.TaskMeta{}}
		}
		inputs.TaskOf = func(_ context.Context, sessionID string) (fleetsessions.TaskRef, bool, string) {
			if sessionID != "w-task" {
				return fleetsessions.TaskRef{}, false, ""
			}
			return fleetsessions.TaskRef{
				Title: "Task One",
				Path:  filepath.Join(f.vault, "25 Tasks", "Task One.md"),
			}, true, ""
		}
		verdict, code := answertier.VerdictOf(
			context.Background(), "w-task", "goal-mgr", fleetRegistry(), inputs,
		)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(verdict.Allowed).To(gomega.BeTrue())
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierGoal))
		gomega.Expect(indexCalls).To(gomega.Equal(0))
	})

	ginkgo.It("falls to the ledger path when TaskOf reports no page", func() {
		indexCalls := 0
		inputs := f.inputs(f.probes(nil, nil))
		inputs.TaskIndex = func(context.Context) fleetsessions.Index {
			indexCalls++
			return fleetsessions.Index{Titles: map[string][]string{}, Meta: map[string]fleetsessions.TaskMeta{}}
		}
		inputs.TaskOf = func(context.Context, string) (fleetsessions.TaskRef, bool, string) {
			return fleetsessions.TaskRef{}, false, ""
		}
		verdict, _ := answertier.VerdictOf(
			context.Background(), "w-missing", "fleet-mgr", fleetRegistry(), inputs,
		)
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierFleet))
		gomega.Expect(indexCalls).To(gomega.Equal(0))
	})
})

var _ = ginkgo.Describe("Resolve: unreadable owner", func() {
	var f *fixture

	ginkgo.BeforeEach(func() {
		f = newFixture()
	})

	ginkgo.It("resolves a worker page without claude_session_id to cannot-tell, never fleet", func() {
		inputs := f.inputs(f.probes(nil, nil))
		inputs.TaskOf = func(context.Context, string) (fleetsessions.TaskRef, bool, string) {
			return fleetsessions.TaskRef{}, false, ""
		}
		registry := fleetRegistry()
		registry["w-unstamped"] = fleetboard.RegistryEntry{Name: "Task One"}
		verdict, code := answertier.VerdictOf(
			context.Background(), "w-unstamped", "goal-mgr", registry, inputs,
		)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(verdict.Allowed).To(gomega.BeFalse())
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierCannotTell))
		gomega.Expect(verdict.Expected).To(gomega.BeEmpty())
		gomega.Expect(verdict.Reason).To(gomega.ContainSubstring("records no claude_session_id"))
	})

	ginkgo.It("does not treat a page stamped by a predecessor as an unstamped page", func() {
		// A freshly spawned worker whose page still carries its predecessor's
		// claude_session_id is unanchored, not a page whose owner was lost: it must
		// fall to the spawner ladder (here: fleet), never to cannot-tell, so nobody
		// gains the right to answer because an owner cannot be read.
		inputs := f.inputs(f.probes(nil, nil))
		inputs.TaskOf = func(context.Context, string) (fleetsessions.TaskRef, bool, string) {
			return fleetsessions.TaskRef{}, false, ""
		}
		inputs.TaskIndex = func(context.Context) fleetsessions.Index {
			return fleetsessions.Index{
				Titles: map[string][]string{"predecessor-session": {"Task One"}},
				TitleDirs: map[string]map[string]bool{
					"task one": {filepath.Join(f.vault, "25 Tasks"): true},
				},
				Meta: map[string]fleetsessions.TaskMeta{},
			}
		}
		registry := fleetRegistry()
		registry["w-unstamped"] = fleetboard.RegistryEntry{Name: "Task One"}
		verdict, code := answertier.VerdictOf(
			context.Background(), "w-unstamped", "fleet-mgr", registry, inputs,
		)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierFleet))
		gomega.Expect(verdict.Expected).To(gomega.Equal("fleet-mgr"))
	})

	ginkgo.It("does not let a same-title stamped page in another vault hide an unstamped page", func() {
		// The page in THIS vault's task directory has no claude_session_id; a stamped
		// page with the same title in another vault is a different page and must not
		// turn this one into "stamped by a predecessor".
		inputs := f.inputs(f.probes(nil, nil))
		inputs.TaskOf = func(context.Context, string) (fleetsessions.TaskRef, bool, string) {
			return fleetsessions.TaskRef{}, false, ""
		}
		inputs.TaskIndex = func(context.Context) fleetsessions.Index {
			return fleetsessions.Index{
				Titles: map[string][]string{"predecessor-session": {"Task One"}},
				TitleDirs: map[string]map[string]bool{
					"task one": {filepath.Join("/other/vault", "25 Tasks"): true},
				},
				Meta: map[string]fleetsessions.TaskMeta{},
			}
		}
		registry := fleetRegistry()
		registry["w-unstamped"] = fleetboard.RegistryEntry{Name: "Task One"}
		verdict, code := answertier.VerdictOf(
			context.Background(), "w-unstamped", "fleet-mgr", registry, inputs,
		)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierCannotTell))
		gomega.Expect(verdict.Expected).To(gomega.BeEmpty())
		gomega.Expect(verdict.Reason).To(gomega.ContainSubstring("records no claude_session_id"))
	})

	ginkgo.It("does not let a stamped same-title page in an earlier vault hide an unstamped page in another vault", func() {
		// The same-title page in the FIRST vault is stamped by a predecessor; the
		// same-title page in the second vault has no claude_session_id. The unstamped
		// page must still yield cannot-tell, never fleet.
		inputs := f.inputs(f.probes(nil, nil))
		inputs.Roots = []string{"/vault-a", "/vault-b"}
		inputs.TaskOf = func(context.Context, string) (fleetsessions.TaskRef, bool, string) {
			return fleetsessions.TaskRef{}, false, ""
		}
		inputs.IndexFor = func(_ context.Context, vault string) *fleetboard.VaultIndex {
			return fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{
				TaskTitles: []string{"Task One"},
				TaskPaths:  map[string]string{"task one": "25 Tasks/Task One.md"},
				TaskGoals:  map[string][]string{"task one": {"Goal One"}},
			})
		}
		inputs.TaskIndex = func(context.Context) fleetsessions.Index {
			return fleetsessions.Index{
				Titles: map[string][]string{"predecessor-session": {"Task One"}},
				TitleDirs: map[string]map[string]bool{
					"task one": {filepath.Join("/vault-a", "25 Tasks"): true},
				},
				Meta: map[string]fleetsessions.TaskMeta{},
			}
		}
		registry := fleetRegistry()
		registry["w-unstamped"] = fleetboard.RegistryEntry{Name: "Task One"}
		verdict, code := answertier.VerdictOf(
			context.Background(), "w-unstamped", "fleet-mgr", registry, inputs,
		)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(verdict.Allowed).To(gomega.BeFalse())
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierCannotTell))
		gomega.Expect(verdict.Expected).To(gomega.BeEmpty())
		gomega.Expect(verdict.Reason).To(gomega.ContainSubstring("records no claude_session_id"))
	})

	ginkgo.It("treats the worker unanchored when every vault's same-title page is stamped", func() {
		// Both vaults carry a same-title page stamped by a predecessor: no page
		// records a lost owner, so the worker stays unanchored and the spawner
		// ladder applies (here: fleet).
		inputs := f.inputs(f.probes(nil, nil))
		inputs.Roots = []string{"/vault-a", "/vault-b"}
		inputs.TaskOf = func(context.Context, string) (fleetsessions.TaskRef, bool, string) {
			return fleetsessions.TaskRef{}, false, ""
		}
		inputs.IndexFor = func(_ context.Context, vault string) *fleetboard.VaultIndex {
			return fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{
				TaskTitles: []string{"Task One"},
				TaskPaths:  map[string]string{"task one": "25 Tasks/Task One.md"},
				TaskGoals:  map[string][]string{"task one": {"Goal One"}},
			})
		}
		inputs.TaskIndex = func(context.Context) fleetsessions.Index {
			return fleetsessions.Index{
				Titles: map[string][]string{"predecessor-session": {"Task One"}},
				TitleDirs: map[string]map[string]bool{
					"task one": {
						filepath.Join("/vault-a", "25 Tasks"): true,
						filepath.Join("/vault-b", "25 Tasks"): true,
					},
				},
				Meta: map[string]fleetsessions.TaskMeta{},
			}
		}
		registry := fleetRegistry()
		registry["w-unstamped"] = fleetboard.RegistryEntry{Name: "Task One"}
		verdict, code := answertier.VerdictOf(
			context.Background(), "w-unstamped", "fleet-mgr", registry, inputs,
		)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierFleet))
		gomega.Expect(verdict.Expected).To(gomega.Equal("fleet-mgr"))
	})

	ginkgo.It("treats a pathless vault-api index's predecessor-stamped page as unanchored", func() {
		// A vault-api index built without task paths (TaskPaths empty) still names
		// the page; the page is located on disk so a predecessor-stamped page is not
		// misread as unstamped.
		inputs := f.inputs(f.probes(nil, nil))
		inputs.TaskOf = func(context.Context, string) (fleetsessions.TaskRef, bool, string) {
			return fleetsessions.TaskRef{}, false, ""
		}
		inputs.IndexFor = func(context.Context, string) *fleetboard.VaultIndex {
			return fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{
				TaskTitles: []string{"Task One"},
				TaskGoals:  map[string][]string{"task one": {"Goal One"}},
			})
		}
		inputs.TaskIndex = func(context.Context) fleetsessions.Index {
			return fleetsessions.Index{
				Titles: map[string][]string{"predecessor-session": {"Task One"}},
				TitleDirs: map[string]map[string]bool{
					"task one": {filepath.Join(f.vault, "25 Tasks"): true},
				},
				Meta: map[string]fleetsessions.TaskMeta{},
			}
		}
		registry := fleetRegistry()
		registry["w-unstamped"] = fleetboard.RegistryEntry{Name: "Task One"}
		verdict, code := answertier.VerdictOf(
			context.Background(), "w-unstamped", "fleet-mgr", registry, inputs,
		)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierFleet))
		gomega.Expect(verdict.Expected).To(gomega.Equal("fleet-mgr"))
	})

	ginkgo.It("reports cannot-tell when the checked task index cannot be read", func() {
		inputs := f.inputs(f.probes(nil, nil))
		inputs.TaskOf = nil
		inputs.TaskIndex = nil
		inputs.TaskIndexChecked = func(context.Context) (fleetsessions.Index, string) {
			return fleetsessions.Index{}, "the task page listing could not be read completely"
		}
		verdict, code := answertier.VerdictOf(
			context.Background(), "w-task", "goal-mgr", fleetRegistry(), inputs,
		)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierCannotTell))
		gomega.Expect(verdict.Expected).To(gomega.BeEmpty())
		gomega.Expect(verdict.Reason).To(gomega.ContainSubstring("could not be read completely"))
	})

	ginkgo.It("never resolves the name-matched page's live manager as the owner", func() {
		// Task One's goal (Goal One) has a live goal manager in fleetRegistry; the
		// name match must still only ever lead to cannot-tell, never to an owner.
		inputs := f.inputs(f.probes(nil, nil))
		inputs.TaskOf = func(context.Context, string) (fleetsessions.TaskRef, bool, string) {
			return fleetsessions.TaskRef{}, false, ""
		}
		registry := fleetRegistry()
		registry["w-unstamped"] = fleetboard.RegistryEntry{Name: "Task One"}
		verdict, code := answertier.VerdictOf(
			context.Background(), "w-unstamped", "goal-mgr", registry, inputs,
		)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(verdict.Allowed).To(gomega.BeFalse())
		gomega.Expect(verdict.Expected).To(gomega.BeEmpty())
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierCannotTell))
	})

	ginkgo.It("resolves a partial task index to cannot-tell, never fleet", func() {
		inputs := f.inputs(f.probes(nil, nil))
		inputs.TaskOf = func(context.Context, string) (fleetsessions.TaskRef, bool, string) {
			return fleetsessions.TaskRef{}, false, "the task page listing could not be read completely"
		}
		verdict, code := answertier.VerdictOf(
			context.Background(), "w-task", "fleet-mgr", fleetRegistry(), inputs,
		)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierCannotTell))
		gomega.Expect(verdict.Expected).To(gomega.BeEmpty())
		gomega.Expect(verdict.Reason).To(gomega.ContainSubstring("could not be read completely"))
	})

	ginkgo.It("resolves a vault-api row without a session to cannot-tell, never fleet", func() {
		probes := f.probes(map[string]bool{
			"goal-mgr": true, "goal2-mgr": true, "topic-mgr": true, "topic2-mgr": true,
		}, nil)
		probes.PageLister = fakeLister{rows: map[string][]pkg.VaultAPIRow{
			"goal": {
				{Vault: "vault", Path: "24 Goals/Goal One.md", SessionID: ""},
				{Vault: "vault", Path: "24 Goals/Goal Two.md", SessionID: "goal2-mgr"},
			},
			"topic": {
				{Vault: "vault", Path: "23 Topics/Topic One.md", SessionID: "topic-mgr"},
				{Vault: "vault", Path: "23 Topics/Topic Two.md", SessionID: "topic2-mgr"},
			},
		}}
		inputs := f.inputs(probes)
		verdict, code := answertier.VerdictOf(
			context.Background(), "w-task", "fleet-mgr", fleetRegistry(), inputs,
		)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierCannotTell))
		gomega.Expect(verdict.Expected).To(gomega.BeEmpty())
		gomega.Expect(verdict.Reason).To(gomega.ContainSubstring("records no session in the vault-api index"))
		gomega.Expect(verdict.Reason).To(gomega.ContainSubstring("Goal One"))
	})
})

var _ = ginkgo.Describe("FleetManagerSessionLive: a dead registration does not hide a live one", func() {
	ginkgo.It("prefers a live Fleet Manager over a dead one with the same name", func() {
		registry := fleetboard.Registry{
			"fleet-dead": {Name: "Fleet Manager"},
			"fleet-live": {Name: "Fleet Manager"},
		}
		liveness := map[string]bool{"fleet-dead": false, "fleet-live": true}
		gomega.Expect(answertier.FleetManagerSessionLive(registry, liveness)).
			To(gomega.Equal("fleet-live"))
	})

	ginkgo.It("does not name a dead Fleet Manager as the expected tier", func() {
		f := newFixture()
		inputs := f.inputs(f.probes(nil, nil))
		inputs.TaskOf = func(context.Context, string) (fleetsessions.TaskRef, bool, string) {
			return fleetsessions.TaskRef{}, false, ""
		}
		inputs.Liveness = func(context.Context) map[string]bool {
			return map[string]bool{"fleet-dead": false}
		}
		registry := fleetboard.Registry{"fleet-dead": {Name: "Fleet Manager"}}
		verdict, code := answertier.VerdictOf(
			context.Background(), "w-orphan", "fleet-dead", registry, inputs,
		)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(verdict.Tier).To(gomega.Equal(answertier.TierCannotTell))
		gomega.Expect(verdict.Expected).To(gomega.BeEmpty())
	})

	ginkgo.It("keeps the deterministic pick when liveness carries no evidence", func() {
		registry := fleetboard.Registry{
			"fleet-b": {Name: "Fleet Manager"},
			"fleet-a": {Name: "Fleet Manager"},
		}
		gomega.Expect(answertier.FleetManagerSessionLive(registry, nil)).
			To(gomega.Equal("fleet-a"))
	})

	ginkgo.It("returns empty when no Fleet Manager is registered", func() {
		registry := fleetboard.Registry{"goal-mgr": {Name: "Goal One Goal Manager"}}
		gomega.Expect(answertier.FleetManagerSessionLive(registry, nil)).To(gomega.BeEmpty())
	})

	ginkgo.It("returns empty when the only Fleet Manager is dead and no other is listed", func() {
		registry := fleetboard.Registry{"fleet-dead": {Name: "Fleet Manager"}}
		liveness := map[string]bool{"fleet-dead": false}
		gomega.Expect(answertier.FleetManagerSessionLive(registry, liveness)).To(gomega.BeEmpty())
	})
})
