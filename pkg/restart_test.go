// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bborbe/errors"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// restartArgs marshals one restart_session argument set.
func restartArgs(args map[string]any) json.RawMessage {
	body, err := json.Marshal(args)
	if err != nil {
		panic(err)
	}
	return body
}

var _ = ginkgo.Describe("restartSession refusals", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.It("refuses an id the registry does not list as unknown-session-id", func() {
		server := &RosterToolServer{Registry: &fakeRegistry{}}
		_, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "missing",
		}), "caller")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.HavePrefix(RestartRefusalUnknownSessionID))
	})

	ginkgo.It("refuses two registry entries for one id as ambiguous-pid", func() {
		server := &RosterToolServer{Registry: &fakeRegistry{live: []RegistryEntry{
			{PID: 11, SessionID: "s1", Status: "idle"},
			{PID: 12, SessionID: "s1", Status: "idle"},
		}}}
		_, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "s1",
		}), "caller")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.HavePrefix(RestartRefusalAmbiguousPID))
	})

	ginkgo.It("refuses a mid-turn target as busy-target", func() {
		server := &RosterToolServer{Registry: &fakeRegistry{live: []RegistryEntry{
			{PID: 11, SessionID: "s1", Status: "busy"},
		}}}
		_, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "s1",
		}), "caller")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.HavePrefix(RestartRefusalBusyTarget))
	})

	ginkgo.It("lifts busy-target for a caller that allows the lapse, and nothing else", func() {
		ledger := &fakeLedger{rows: []LedgerRow{
			{SessionID: "s1", Mode: SpawnModeHeadless, Role: RoleAgent},
		}}
		server := &RosterToolServer{
			Registry: &fakeRegistry{live: []RegistryEntry{
				{PID: 11, SessionID: "s1", Status: "busy"},
			}},
			Ledger:      ledger,
			KillProcess: func(int) error { return nil },
		}
		_, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id":       "s1",
			"allow_busy_lapse": true,
			"prompt":           "continue",
		}), "caller")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).NotTo(gomega.HavePrefix(RestartRefusalBusyTarget))
	})

	ginkgo.It("refuses a held session as held-session", func() {
		server := &RosterToolServer{
			Registry: &fakeRegistry{live: []RegistryEntry{
				{PID: 11, SessionID: "s1", Status: "idle"},
			}},
			Hold: func(context.Context, string) (HoldState, error) { return HoldHeld, nil },
		}
		_, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "s1",
		}), "caller")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.HavePrefix(RestartRefusalHeldSession))
	})

	ginkgo.It("refuses a session with no ledger row as role-undetermined", func() {
		server := &RosterToolServer{
			Registry: &fakeRegistry{live: []RegistryEntry{
				{PID: 11, SessionID: "s1", Status: "idle"},
			}},
			Ledger: &fakeLedger{},
		}
		_, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "s1",
		}), "caller")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.HavePrefix(RestartRefusalRoleUndetermined))
	})

	ginkgo.It("refuses a headless restart with no opening turn", func() {
		server := &RosterToolServer{
			Registry: &fakeRegistry{live: []RegistryEntry{
				{PID: 11, SessionID: "s1", Status: "idle"},
			}},
			Ledger: &fakeLedger{rows: []LedgerRow{
				{SessionID: "s1", Mode: SpawnModeHeadless, Role: RoleAgent},
			}},
			KillProcess: func(int) error { return nil },
		}
		_, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "s1",
		}), "caller")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("requires `prompt`"))
	})

	// The composition itself fails closed: an agent whose task cannot be resolved
	// is refused by NAME, not handed a guessed `/vault-cli:work-on-task "…"`.
	ginkgo.It("refuses an unanchored agent resume as no-task-anchor", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(dir, "25 Tasks"), 0o700)).To(gomega.Succeed())
		// A task exists in the vault but names a DIFFERENT session, so nothing
		// claims s1 — the join comes back empty rather than finding a stranger.
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, "25 Tasks", "Someone Else's Work.md"),
			[]byte("---\nclaude_session_id: other-session\nstatus: in_progress\n---\n"),
			0o600,
		)).To(gomega.Succeed())
		server := &RosterToolServer{
			Registry: &fakeRegistry{live: []RegistryEntry{
				{PID: 11, SessionID: "s1", Status: "idle"},
			}},
			Ledger: &fakeLedger{rows: []LedgerRow{
				{SessionID: "s1", Mode: SpawnModeHeadless, Role: RoleAgent},
			}},
			Vaults:      &fakeVaults{vaults: []Vault{{Name: "v", Path: dir}}},
			KillProcess: func(int) error { return nil },
		}
		_, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "s1",
		}), "caller")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.HavePrefix(RestartRefusalNoTaskAnchor))
	})

	// The handed-off case: the task's `claude_session_id:` names a successor while
	// our id survives only in its `metrics_sessions`. A resume would put a second
	// worker on a row this session no longer owns.
	ginkgo.It("refuses a resume of a handed-off session as task-handed-off", func() {
		const own = "aaaaaaaa-0000-4000-8000-000000000001"
		const successor = "bbbbbbbb-0000-4000-8000-000000000002"
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(dir, "25 Tasks"), 0o700)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, "25 Tasks", "Handed Over.md"),
			[]byte("---\nclaude_session_id: "+successor+"\nstatus: in_progress\n"+
				"metrics_sessions:\n"+
				"    - session_id: "+own+"\n"+
				"    - session_id: "+successor+"\n"+
				"---\n"),
			0o600,
		)).To(gomega.Succeed())
		server := &RosterToolServer{
			Registry: &fakeRegistry{live: []RegistryEntry{
				{PID: 11, SessionID: own, Status: "idle"},
			}},
			Ledger: &fakeLedger{rows: []LedgerRow{
				{SessionID: own, Mode: SpawnModeHeadless, Role: RoleAgent},
			}},
			Vaults: &fakeVaults{vaults: []Vault{{Name: "v", Path: dir}}},
			// The row names the successor as its owner and carries `own` only in
			// metrics_sessions — the handed-off shape.
			VaultAPI: &fakeVaultTaskRows{rows: map[string][]VaultAPIRow{
				"v": {{
					Title: "Handed Over", Status: "in_progress", SessionID: successor,
					MetricsSessions: []string{own, successor}, Vault: "v",
				}},
			}},
			KillProcess: func(int) error { return nil },
		}
		_, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": own,
		}), "caller")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.HavePrefix(RestartRefusalTaskHandedOff))
	})

	ginkgo.It("admits a restart of a freshly-started session whose load path predates its start", func() {
		// Before 2026-12-20 the stale-load-path guard refused this restart: the session
		// started AFTER every load-path candidate (launcher and plugin cache), so
		// "nothing would load differently" — and the manager had to `touch` the launcher
		// to get past it. A restart is also a recovery and a reload of runtime state,
		// not only a way to pick up newer code, so the guard is gone: a fresh session
		// restarts without touching the launcher.
		var killed []int
		supervisor := &toolSupervisor{live: make(chan Event, 8)}
		server := &RosterToolServer{
			Registry: &fakeRegistry{live: []RegistryEntry{
				{PID: 999999999, SessionID: "s1", Status: "idle", Cwd: "/tmp", Entrypoint: "sdk-cli"},
			}},
			Ledger: &fakeLedger{rows: []LedgerRow{
				{SessionID: "s1", Mode: SpawnModeHeadless, Role: RoleAgent,
					SpawnedAt: time.Now().UTC().Format(time.RFC3339)},
			}},
			Supervisor: supervisor,
			KillProcess: func(pid int) error {
				killed = append(killed, pid)
				return nil
			},
		}
		_, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "s1",
			"prompt":     "continue",
		}), "caller")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(killed).To(gomega.Equal([]int{999999999}))
		gomega.Expect(supervisor.spawned).To(gomega.HaveLen(1))
	})

	ginkgo.It("refuses a mode override from an agent caller", func() {
		server := &RosterToolServer{
			Registry: &fakeRegistry{live: []RegistryEntry{
				{PID: 11, SessionID: "s1", Status: "idle", Cwd: "/tmp"},
			}},
			Ledger: &fakeLedger{rows: []LedgerRow{
				{SessionID: "s1", Mode: SpawnModeHeadless, Role: RoleAgent},
				{SessionID: "caller", Mode: SpawnModeHeadless, Role: RoleAgent},
			}},
			KillProcess: func(int) error { return nil },
		}
		_, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "s1",
			"mode":       RestartModeInteractive,
			"prompt":     "continue",
		}), "caller")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.HavePrefix(RestartRefusalOverrideNotPermitted))
	})

	ginkgo.It("allows a mode override from a manager caller", func() {
		server := &RosterToolServer{
			Registry: &fakeRegistry{live: []RegistryEntry{
				{PID: 11, SessionID: "s1", Status: "idle", Cwd: "/tmp"},
			}},
			Ledger: &fakeLedger{rows: []LedgerRow{
				{SessionID: "s1", Mode: SpawnModeHeadless, Role: RoleAgent},
				{SessionID: "caller", Mode: SpawnModeInteractive, Role: RoleManager},
			}},
			KillProcess: func(int) error { return nil },
		}
		_, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "s1",
			"mode":       RestartModeInteractive,
			"prompt":     "continue",
		}), "caller")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).NotTo(gomega.HavePrefix(RestartRefusalOverrideNotPermitted))
	})

	ginkgo.It("reports a failed kill instead of resuming", func() {
		server := &RosterToolServer{
			Registry: &fakeRegistry{live: []RegistryEntry{
				{PID: 11, SessionID: "s1", Status: "idle", Cwd: "/tmp"},
			}},
			Ledger: &fakeLedger{rows: []LedgerRow{
				{SessionID: "s1", Mode: SpawnModeHeadless, Role: RoleAgent},
			}},
			Supervisor:  &toolSupervisor{live: make(chan Event, 8)},
			KillProcess: func(int) error { return errors.New(ctx, "EPERM") },
		}
		_, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "s1",
			"prompt":     "continue",
		}), "caller")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("kill pid 11 failed"))
	})

	ginkgo.It("kills the registry pid before resuming", func() {
		// ⚠️ The pid is above `pid_max`, not an arbitrary small number. `restartSession` confirms
		// the kill by probing the REAL process table, independently of the injected KillProcess,
		// so a fixture pid that a runner happens to have in use makes this spec fail on that
		// runner only — measured 2026-12-13: pid 4242 was live on the CI host and the spec
		// reported "did not exit within the bound" while passing locally.
		var killed []int
		supervisor := &toolSupervisor{live: make(chan Event, 8)}
		server := &RosterToolServer{
			Registry: &fakeRegistry{live: []RegistryEntry{
				{PID: 999999999, SessionID: "s1", Status: "idle", Cwd: "/tmp"},
			}},
			Ledger: &fakeLedger{rows: []LedgerRow{
				{SessionID: "s1", Mode: SpawnModeHeadless, Role: RoleAgent},
			}},
			Supervisor: supervisor,
			KillProcess: func(pid int) error {
				killed = append(killed, pid)
				return nil
			},
		}
		_, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "s1",
			"prompt":     "continue",
		}), "caller")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(killed).To(gomega.Equal([]int{999999999}))
		gomega.Expect(supervisor.spawned).To(gomega.HaveLen(1))
	})
})

// fakeRestartSpawner records the tab request a restart made.
type fakeRestartSpawner struct {
	request TabSpawnRequest
	called  bool
}

func (f *fakeRestartSpawner) Preflight(context.Context, TabSpawnRequest) error { return nil }

func (f *fakeRestartSpawner) Spawn(
	_ context.Context,
	request TabSpawnRequest,
) (*TabSpawnResult, error) {
	f.called = true
	f.request = request
	return &TabSpawnResult{
		SessionID: request.Resume, PaneID: "p1", TabName: "t",
		Launcher: request.Launcher, Source: request.LauncherSource,
	}, nil
}

var _ = ginkgo.Describe("restartSession resume paths", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.It("refuses an absent resume of a session the registry still names", func() {
		server := &RosterToolServer{
			Registry: &fakeRegistry{live: []RegistryEntry{
				{PID: 11, SessionID: "s1", Status: "idle", Cwd: "/tmp"},
			}},
			Ledger: &fakeLedger{rows: []LedgerRow{
				{SessionID: "s1", Mode: SpawnModeHeadless, Role: RoleAgent, Cwd: "/tmp"},
			}},
			Supervisor:  &toolSupervisor{live: make(chan Event, 8)},
			KillProcess: func(int) error { return nil },
		}
		_, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "s1",
			"absent":     true,
			"prompt":     "continue",
		}), "caller")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.HavePrefix(RestartRefusalNotAbsent))
	})

	ginkgo.It("refuses an absent resume with no ledger row", func() {
		server := &RosterToolServer{
			Ledger:     &fakeLedger{},
			Supervisor: &toolSupervisor{live: make(chan Event, 8)},
		}
		_, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "s1",
			"absent":     true,
			"prompt":     "continue",
		}), "caller")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.HavePrefix(RestartRefusalUnknownSessionID))
	})

	ginkgo.It("resumes an absent session from its ledger row without killing anything", func() {
		var killed []int
		supervisor := &toolSupervisor{live: make(chan Event, 8)}
		server := &RosterToolServer{
			Ledger: &fakeLedger{rows: []LedgerRow{
				{SessionID: "s1", Mode: SpawnModeHeadless, Role: RoleAgent,
					Label: "task", Cwd: "/tmp"},
			}},
			Supervisor:  supervisor,
			KillProcess: func(pid int) error { killed = append(killed, pid); return nil },
		}
		_, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "s1",
			"absent":     true,
			"prompt":     "continue",
		}), "caller")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(killed).To(gomega.BeEmpty())
		gomega.Expect(supervisor.spawned).To(gomega.HaveLen(1))
	})

	ginkgo.It("refuses an absent resume of a held session as held-session", func() {
		// A held session that has exited leaves no registry entry, so absence alone
		// must not release the hold: the operator's hold outlives the process.
		server := &RosterToolServer{
			Ledger: &fakeLedger{rows: []LedgerRow{
				{SessionID: "s1", Mode: SpawnModeHeadless, Role: RoleAgent, Cwd: "/tmp"},
			}},
			Hold:       func(context.Context, string) (HoldState, error) { return HoldHeld, nil },
			Supervisor: &toolSupervisor{live: make(chan Event, 8)},
		}
		_, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "s1",
			"absent":     true,
			"prompt":     "continue",
		}), "caller")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.HavePrefix(RestartRefusalHeldSession))
	})

	ginkgo.It("builds an agent's opening turn from the task that claims its session", func() {
		dir, err := os.MkdirTemp("", "restart-prompt-*")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		ginkgo.DeferCleanup(func() { _ = os.RemoveAll(dir) })
		gomega.Expect(os.MkdirAll(filepath.Join(dir, "25 Tasks"), 0o700)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, "25 Tasks", "Fix the Thing.md"),
			[]byte("---\nclaude_session_id: s1\nstatus: in_progress\n---\n"),
			0o600,
		)).To(gomega.Succeed())
		supervisor := &toolSupervisor{live: make(chan Event, 8)}
		server := &RosterToolServer{
			Ledger: &fakeLedger{rows: []LedgerRow{
				{SessionID: "s1", Mode: SpawnModeHeadless, Role: RoleAgent,
					Label: "task", Cwd: "/tmp"},
			}},
			Vaults: &fakeVaults{vaults: []Vault{{Name: "v", Path: dir}}},
			VaultAPI: &fakeVaultTaskRows{rows: map[string][]VaultAPIRow{
				"v": {{Title: "Fix the Thing", Status: "in_progress", SessionID: "s1", Vault: "v"}},
			}}, Supervisor: supervisor,
			KillProcess: func(int) error { return nil },
		}
		// No caller prompt: the wrapper resolves the task by session id itself.
		_, err = server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "s1",
			"absent":     true,
		}), "caller")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(supervisor.sent).
			To(gomega.ContainElement(`/vault-cli:work-on-task "Fix the Thing"`))
	})

	ginkgo.It("leaves a manager's opening turn to the caller", func() {
		dir, err := os.MkdirTemp("", "restart-prompt-*")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		ginkgo.DeferCleanup(func() { _ = os.RemoveAll(dir) })
		gomega.Expect(os.MkdirAll(filepath.Join(dir, "25 Tasks"), 0o700)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, "25 Tasks", "Manage the Thing.md"),
			[]byte("---\nclaude_session_id: s1\nstatus: in_progress\n---\n"),
			0o600,
		)).To(gomega.Succeed())
		server := &RosterToolServer{
			Vaults: &fakeVaults{vaults: []Vault{{Name: "v", Path: dir}}},
		}
		// A manager's subject is only the caller's to resolve, so the auto-built
		// prompt must not be invented for it — and no anchor token is raised, because
		// the missing turn is the caller's to supply, not a failed composition.
		prompt, refusal := server.restartPrompt(ctx, restartSessionArgs{SessionID: "s1"},
			restartPlan{role: RoleManager})
		gomega.Expect(prompt).To(gomega.BeEmpty())
		gomega.Expect(refusal).To(gomega.BeEmpty())
	})

	ginkgo.It("resumes the session headless through the supervisor", func() {
		supervisor := &toolSupervisor{live: make(chan Event, 8)}
		server := &RosterToolServer{
			Registry: &fakeRegistry{live: []RegistryEntry{
				{PID: 11, SessionID: "s1", Status: "idle", Cwd: "/tmp"},
			}},
			Ledger: &fakeLedger{rows: []LedgerRow{
				{SessionID: "s1", Mode: SpawnModeHeadless, Role: RoleAgent, Label: "task"},
			}},
			Supervisor:  supervisor,
			KillProcess: func(int) error { return nil },
		}
		out, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "s1",
			"prompt":     "continue",
		}), "caller")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(out).To(gomega.ContainSubstring("resumed_from"))
		gomega.Expect(supervisor.spawned).To(gomega.HaveLen(1))
		gomega.Expect(supervisor.spawned[0].Resume).To(gomega.Equal("s1"))
	})

	ginkgo.It("resumes a tab with the operator override and the resumed id", func() {
		spawner := &fakeRestartSpawner{}
		server := &RosterToolServer{
			Registry: &fakeRegistry{live: []RegistryEntry{
				{PID: 11, SessionID: "s1", Status: "idle", Cwd: "/tmp"},
			}},
			Ledger: &fakeLedger{rows: []LedgerRow{
				{SessionID: "s1", Mode: SpawnModeHeadless, Role: RoleAgent, Label: "task"},
			}},
			Spawner:     spawner,
			KillProcess: func(int) error { return nil },
		}
		// The empty caller is the operator's own route, the only MCP-external caller
		// allowed to override Rule 2 without a manager/human role.
		_, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "s1",
			"mode":       RestartModeInteractive,
			"prompt":     "continue",
		}), "")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(spawner.called).To(gomega.BeTrue())
		gomega.Expect(spawner.request.Resume).To(gomega.Equal("s1"))
		gomega.Expect(spawner.request.AllowAgentTab).To(gomega.BeTrue())
		gomega.Expect(spawner.request.ModeSource).To(gomega.Equal(RestartModeSourceOverride))
	})
})

// The switch through the REAL tab spawner. A fake spawner accepts any request, so
// it could not see that the spawner's own role resolution refused the agent tab the
// restart had already killed a session for (2026-12-27).
var _ = ginkgo.Describe("restartSession mode switch through the real tab spawner", func() {
	var ctx context.Context
	var killed []int
	var tabs *fakeTabClient
	var roleMap *fakeRoleMap
	var ledger *fakeLedger
	var server *RosterToolServer

	switchToTab := func() (string, error) {
		return server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "s1",
			"mode":       RestartModeInteractive,
			"prompt":     "continue",
		}), "")
	}

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		killed = nil
		dir := ginkgo.GinkgoT().TempDir()
		tabs = &fakeTabClient{}
		roleMap = &fakeRoleMap{entries: map[string]RoleMapEntry{
			"Managers": {Chip: new("orange"), WindowID: new(14)},
			"Direct":   {Chip: new("cyan"), WindowID: new(12)},
		}}
		registry := &fakeRegistry{
			names: map[string][]string{},
			live:  []RegistryEntry{{PID: 999999999, SessionID: "s1", Status: "idle", Cwd: dir}},
		}
		ledger = &fakeLedger{rows: []LedgerRow{
			{SessionID: "s1", Mode: SpawnModeHeadless, Role: RoleAgent, Label: "task"},
		}}
		vaults := &fakeVaults{vaults: []Vault{{
			Name:           "v1",
			Path:           dir,
			ClaudeScript:   "/scripts/cc-v1",
			WorkerLauncher: "/scripts/cc-v1",
		}}}
		server = &RosterToolServer{
			Registry: registry,
			Ledger:   ledger,
			Vaults:   vaults,
			Spawner: &tabSpawner{
				tabs:     tabs,
				registry: registry,
				roleMap:  roleMap,
				vaults:   vaults,
				ledger:   ledger,
				now:      steppingClock(),
				sleep:    func(time.Duration) {},
			},
			KillProcess: func(pid int) error {
				killed = append(killed, pid)
				return nil
			},
		}
	})

	ginkgo.It("resumes an agent session as a tab in the Direct window", func() {
		_, err := switchToTab()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(killed).To(gomega.Equal([]int{999999999}))
		gomega.Expect(tabs.spawned).To(gomega.HaveLen(1))
		gomega.Expect(tabs.spawned[0].Resume).To(gomega.Equal("s1"))
		gomega.Expect(*tabs.spawned[0].WindowID).To(gomega.Equal(12))
	})

	ginkgo.It("leaves the session running when the tab's window cannot be resolved", func() {
		roleMap.err = errors.Errorf(ctx, "role map unreadable")
		_, err := switchToTab()
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("role map unreadable"))
		gomega.Expect(killed).To(gomega.BeEmpty())
		gomega.Expect(tabs.spawned).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("resolveRestartMode", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.It("carries the recorded mode when the caller asks for carried", func() {
		mode, source, err := resolveRestartMode(ctx, RestartModeCarried, SpawnModeHeadless, RoleAgent)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(mode).To(gomega.Equal(SpawnModeHeadless))
		gomega.Expect(source).To(gomega.Equal(RestartModeSourceCarried))
	})

	ginkgo.It("treats an explicit headless as an override", func() {
		mode, source, err := resolveRestartMode(ctx, RestartModeHeadless, SpawnModeInteractive, RoleManager)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(mode).To(gomega.Equal(SpawnModeHeadless))
		gomega.Expect(source).To(gomega.Equal(RestartModeSourceOverride))
	})

	ginkgo.It("treats an explicit interactive as an override", func() {
		mode, source, err := resolveRestartMode(ctx, RestartModeInteractive, SpawnModeHeadless, RoleAgent)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(mode).To(gomega.Equal(SpawnModeInteractive))
		gomega.Expect(source).To(gomega.Equal(RestartModeSourceOverride))
	})

	ginkgo.It("falls back to the role's mode when the row records none", func() {
		mode, source, err := resolveRestartMode(ctx, "", "", RoleManager)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(mode).To(gomega.Equal(SpawnModeInteractive))
		gomega.Expect(source).To(gomega.Equal(RestartModeSourceCarried))
	})

	ginkgo.It("refuses an unknown mode", func() {
		_, _, err := resolveRestartMode(ctx, "sideways", SpawnModeHeadless, RoleAgent)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(strings.Contains(err.Error(), "not a restart mode")).To(gomega.BeTrue())
	})
})

// sc3Caps refuses an UNNAMED worker start at the soft limit and admits an
// operator-named one — the soft-to-hard exemption SC3's second clause is about.
//
// ⚠️ The exemption is the caller's assertion, never inferred: this fake exists so
// the test can prove the restart passes `operator_named` through to the cap
// rather than swallowing it.
type sc3Caps struct{}

func (sc3Caps) CheckWorker(_ context.Context, _ string, operatorNamed bool) error {
	if operatorNamed {
		return nil
	}
	return errors.Errorf(
		context.Background(),
		"the worker cap is reached: 3 live, 3 allowed (axis \"worker\", \"spawn.maxWorkerSoft\")",
	)
}

func (sc3Caps) CheckManager(context.Context, string, []string, bool) error { return nil }

func (sc3Caps) ReserveStart(context.Context) error { return nil }

var _ = ginkgo.Describe("restartSession caps", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.It("refuses an unnamed restart at the soft cap and admits an operator-named one", func() {
		server := &RosterToolServer{
			Registry: &fakeRegistry{live: []RegistryEntry{
				{PID: 11, SessionID: "s1", Status: "idle", Cwd: "/tmp"},
			}},
			Ledger: &fakeLedger{rows: []LedgerRow{
				{SessionID: "s1", Mode: SpawnModeHeadless, Role: RoleAgent, Label: "task"},
			}},
			Caps:        sc3Caps{},
			Supervisor:  &toolSupervisor{live: make(chan Event, 8)},
			KillProcess: func(int) error { return nil },
		}
		// Unnamed: the cap refuses, and the preflight runs BEFORE the kill, so the
		// target is still alive when this returns.
		_, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "s1",
			"prompt":     "continue",
		}), "caller")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("cap is reached"))

		// Operator-named: the same restart passes the soft cap.
		_, err = server.restartSession(ctx, restartArgs(map[string]any{
			"session_id":     "s1",
			"prompt":         "continue",
			"operator_named": true,
		}), "caller")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})

	ginkgo.It("admits a restart at the interactive cap by excluding the target session from the census", func() {
		// Measured 2026-12-20: spawn.maxInteractiveSoft=10 with ten live interactive
		// sessions including the target — the preflight counted the target itself and
		// refused the restart. The target is killed and replaced by the resumed
		// session, so it is the same population before and after and must not occupy
		// the last slot against itself.
		path := writeSpawnConfig(`{"spawn":{"maxConcurrent":2,"maxConcurrentHard":6,` +
			`"maxInteractive":2,"maxInteractiveHard":4,"maxHeadless":0,"maxStartsPerMinute":0}}`)
		rows := []LedgerRow{
			{SessionID: "a", Mode: SpawnModeInteractive, Role: RoleAgent},
			{SessionID: "b", Mode: SpawnModeInteractive, Role: RoleAgent, Label: "task"},
		}
		spawner := &fakeRestartSpawner{}
		server := &RosterToolServer{
			Registry: &fakeRegistry{live: []RegistryEntry{
				{PID: 999999999, SessionID: "b", Status: "idle", Cwd: "/tmp"},
			}},
			Ledger: &fakeLedger{rows: rows},
			Caps: testCaps(
				&rosterLedger{rows: rows},
				&stubHeartbeats{rows: []HeartbeatRow{liveBeat("a"), liveBeat("b")}},
				path,
				ginkgo.GinkgoT().TempDir(),
			),
			Spawner:     spawner,
			KillProcess: func(int) error { return nil },
		}
		// The cap still binds an ordinary spawn at this count — the exclusion is the
		// target's alone, not a loosened cap.
		_, err := server.spawnAgent(ctx, json.RawMessage(`{"prompt":"x","role":"human"}`), "spawner")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring(
			"the worker interactive cap is reached: 2 live, 2 allowed"))

		// The restart of one of the two counted sessions is admitted.
		_, err = server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "b",
		}), "caller")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(spawner.called).To(gomega.BeTrue())
		gomega.Expect(spawner.request.Resume).To(gomega.Equal("b"))
	})
})

// hardCapCaps models the HARD limit: below it an operator-named start passes,
// at it nothing does — not even an operator-named one.
//
// ⚠️ That asymmetry is the whole point. The soft limit has an exemption; the hard
// limit does not, so a restart must be refused there exactly as a spawn is. A fake
// that refused both alike would pass this test even if the code ignored the cap.
type hardCapCaps struct{ named []bool }

func (c *hardCapCaps) CheckWorker(_ context.Context, _ string, operatorNamed bool) error {
	c.named = append(c.named, operatorNamed)
	return errors.Errorf(
		context.Background(),
		"the worker cap is reached: 6 live, 6 allowed (axis \"worker\", \"spawn.maxWorkerHard\")",
	)
}

func (c *hardCapCaps) CheckManager(context.Context, string, []string, bool) error { return nil }

func (c *hardCapCaps) ReserveStart(context.Context) error { return nil }

var _ = ginkgo.Describe("restartSession hard cap", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.It("refuses a restart at the hard cap even when the caller names it", func() {
		caps := &hardCapCaps{}
		server := &RosterToolServer{
			Registry: &fakeRegistry{live: []RegistryEntry{
				{PID: 11, SessionID: "s1", Status: "idle", Cwd: "/tmp"},
			}},
			Ledger: &fakeLedger{rows: []LedgerRow{
				{SessionID: "s1", Mode: SpawnModeHeadless, Role: RoleAgent, Label: "task"},
			}},
			Caps:        caps,
			Supervisor:  &toolSupervisor{live: make(chan Event, 8)},
			KillProcess: func(int) error { return nil },
		}
		_, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id":     "s1",
			"prompt":         "continue",
			"operator_named": true,
		}), "caller")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("spawn.maxWorkerHard"))
		// The cap was consulted WITH the caller's assertion and still refused —
		// so the refusal is the hard limit, not a dropped flag.
		gomega.Expect(caps.named).To(gomega.Equal([]bool{true}))
	})
})

var _ = ginkgo.Describe("restartSession launcher", func() {
	var (
		ctx     context.Context
		killed  []int
		spawner *fakeRestartSpawner
		script  string
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		killed = nil
		spawner = &fakeRestartSpawner{}
		script = filepath.Join(ginkgo.GinkgoT().TempDir(), "cc-own")
		gomega.Expect(os.WriteFile(
			script, []byte("#!/bin/bash\nexec claude --permission-mode \"${CC_PERMISSION_MODE}\"\n"), 0o700, // #nosec G306
		)).To(gomega.Succeed())
	})

	newServer := func(role, mode string) *RosterToolServer {
		return &RosterToolServer{
			Registry: &fakeRegistry{live: []RegistryEntry{
				{PID: 11, SessionID: "s1", Status: "idle", Cwd: "/tmp"},
			}},
			Ledger: &fakeLedger{rows: []LedgerRow{
				{SessionID: "s1", Mode: mode, Role: role, Label: "subject"},
			}},
			Spawner:     spawner,
			KillProcess: func(pid int) error { killed = append(killed, pid); return nil },
		}
	}
	restart := func(server *RosterToolServer) (string, error) {
		return server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "s1",
			"prompt":     "continue",
		}), "caller")
	}

	ginkgo.It("restarts a manager tab on the launcher its page names", func() {
		server := newServer(RoleManager, SpawnModeInteractive)
		server.ResumeLauncher = func(_ context.Context, sessionID, cwd, role string) (string, string, error) {
			gomega.Expect(sessionID).To(gomega.Equal("s1"))
			gomega.Expect(cwd).To(gomega.Equal("/tmp"))
			gomega.Expect(role).To(gomega.Equal(RoleManager))
			return script, "subject", nil
		}
		_, err := restart(server)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(spawner.request.Launcher).To(gomega.Equal(script))
		gomega.Expect(spawner.request.LauncherSource).To(gomega.Equal("subject"))
	})

	ginkgo.It("restarts a worker tab on its task's own launcher", func() {
		server := newServer(RoleHuman, SpawnModeInteractive)
		server.ResumeLauncher = func(context.Context, string, string, string) (string, string, error) {
			return script, "task", nil
		}
		_, err := restart(server)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(spawner.request.Launcher).To(gomega.Equal(script))
	})

	ginkgo.It("names the launcher the tab ran and the rule that chose it", func() {
		server := newServer(RoleManager, SpawnModeInteractive)
		server.ResumeLauncher = func(context.Context, string, string, string) (string, string, error) {
			return script, "subject", nil
		}
		out, err := restart(server)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var reply map[string]any
		gomega.Expect(json.Unmarshal([]byte(out), &reply)).To(gomega.Succeed())
		gomega.Expect(reply).To(gomega.HaveKeyWithValue("launcher", script))
		gomega.Expect(reply).To(gomega.HaveKeyWithValue("launcher_source", "subject"))
	})

	ginkgo.It("refuses a manager whose launcher is unresolved and leaves it alive", func() {
		server := newServer(RoleManager, SpawnModeInteractive)
		server.ResumeLauncher = func(context.Context, string, string, string) (string, string, error) {
			return "", "", errors.New(ctx, "vault-api is down")
		}
		_, err := restart(server)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.HavePrefix(RestartRefusalLauncherUnresolved))
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("vault-api is down"))
		gomega.Expect(killed).To(gomega.BeEmpty())
		gomega.Expect(spawner.called).To(gomega.BeFalse())
	})

	ginkgo.It("refuses a manager whose launcher cannot be executed and leaves it alive", func() {
		gomega.Expect(os.Chmod(script, 0o600)).To(gomega.Succeed())
		server := newServer(RoleManager, SpawnModeInteractive)
		server.ResumeLauncher = func(context.Context, string, string, string) (string, string, error) {
			return script, "subject", nil
		}
		_, err := restart(server)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.HavePrefix(RestartRefusalLauncherUnresolved))
		gomega.Expect(killed).To(gomega.BeEmpty())
	})

	ginkgo.It("restarts a headless worker on its task's own launcher and names it", func() {
		supervisor := &toolSupervisor{live: make(chan Event, 8)}
		server := newServer(RoleAgent, SpawnModeHeadless)
		server.Supervisor = supervisor
		server.ResumeLauncher = func(context.Context, string, string, string) (string, string, error) {
			return script, "task", nil
		}
		out, err := restart(server)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(supervisor.spawned).To(gomega.HaveLen(1))
		gomega.Expect(supervisor.spawned[0].Launcher).To(gomega.Equal(script))
		var reply map[string]any
		gomega.Expect(json.Unmarshal([]byte(out), &reply)).To(gomega.Succeed())
		gomega.Expect(reply).To(gomega.HaveKeyWithValue("launcher", script))
		gomega.Expect(reply).To(gomega.HaveKeyWithValue("launcher_source", "task"))
	})

	ginkgo.It("keeps a worker's default when its page cannot decide, and says why", func() {
		supervisor := &toolSupervisor{live: make(chan Event, 8)}
		server := newServer(RoleAgent, SpawnModeHeadless)
		server.Supervisor = supervisor
		server.ResumeLauncher = func(context.Context, string, string, string) (string, string, error) {
			return "", "", errors.New(ctx, "2 task pages claim session s1")
		}
		out, err := restart(server)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(supervisor.spawned).To(gomega.HaveLen(1))
		gomega.Expect(out).To(gomega.ContainSubstring("2 task pages claim session s1"))
	})
})

var _ = ginkgo.Describe("restartSession cwd after a vault move", func() {
	var (
		ctx     context.Context
		spawner *fakeRestartSpawner
		script  string
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		spawner = &fakeRestartSpawner{}
		script = filepath.Join(ginkgo.GinkgoT().TempDir(), "cc-own")
		gomega.Expect(os.WriteFile(
			script, []byte("#!/bin/bash\nexec claude --permission-mode \"${CC_PERMISSION_MODE}\"\n"), 0o700, // #nosec G306
		)).To(gomega.Succeed())
	})

	// A pre-move session's transcript began under one of the three old roots and
	// its spawn-ledger row still carries that old cwd, while its live registry
	// entry carries the session's current cwd under the new root. The restart must
	// use the live registry cwd — the ledger cwd is spawn-time history.
	ginkgo.DescribeTable("a pre-move session restarts at its live registry cwd",
		func(oldCwd, newCwd string) {
			server := &RosterToolServer{
				Registry: &fakeRegistry{live: []RegistryEntry{
					{PID: 11, SessionID: "s1", Status: "idle", Cwd: newCwd},
				}},
				Ledger: &fakeLedger{rows: []LedgerRow{
					{SessionID: "s1", Mode: SpawnModeInteractive, Role: RoleManager, Label: "subject", Cwd: oldCwd},
				}},
				Spawner:     spawner,
				KillProcess: func(int) error { return nil },
			}
			server.ResumeLauncher = func(_ context.Context, sessionID, cwd, role string) (string, string, error) {
				gomega.Expect(sessionID).To(gomega.Equal("s1"))
				gomega.Expect(cwd).To(gomega.Equal(newCwd))
				gomega.Expect(role).To(gomega.Equal(RoleManager))
				return script, "subject", nil
			}
			_, err := server.restartSession(ctx, restartArgs(map[string]any{
				"session_id": "s1",
				"prompt":     "continue",
			}), "caller")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(spawner.called).To(gomega.BeTrue())
			gomega.Expect(spawner.request.Cwd).To(gomega.Equal(newCwd))
		},
		ginkgo.Entry("transcript first cwd under the old Obsidian root", "/old/Documents/Obsidian/private-personal", "/new/vaults/private-personal"),
		ginkgo.Entry("transcript first cwd under the old Assistant root", "/old/Documents/Assistant/Personal", "/new/assistants/Personal"),
		ginkgo.Entry("transcript first cwd under the old workspaces root", "/old/Documents/workspaces/scripts", "/new/code/scripts"),
	)

	ginkgo.It("keeps the ledger row cwd when the registry entry carries none", func() {
		server := &RosterToolServer{
			Registry: &fakeRegistry{live: []RegistryEntry{
				{PID: 11, SessionID: "s1", Status: "idle", Cwd: ""},
			}},
			Ledger: &fakeLedger{rows: []LedgerRow{
				{SessionID: "s1", Mode: SpawnModeInteractive, Role: RoleManager, Label: "subject", Cwd: "/tmp"},
			}},
			Spawner:     spawner,
			KillProcess: func(int) error { return nil },
		}
		server.ResumeLauncher = func(_ context.Context, sessionID, cwd, role string) (string, string, error) {
			gomega.Expect(cwd).To(gomega.Equal("/tmp"))
			return script, "subject", nil
		}
		_, err := server.restartSession(ctx, restartArgs(map[string]any{
			"session_id": "s1",
			"prompt":     "continue",
		}), "caller")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(spawner.request.Cwd).To(gomega.Equal("/tmp"))
	})
})
