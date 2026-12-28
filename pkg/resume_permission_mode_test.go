// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// These specs pin the resume-from-ledger contract: a resume carries the
// session's recorded spawn configuration instead of the wrapper defaults, so a
// worker spawned acceptEdits (or switched to it) comes back acceptEdits, and a
// missing, unknown or tampered record never grants more rights than it holds.
var _ = ginkgo.Describe("resume from the spawn ledger", func() {
	const resumed = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"

	captureLog := func() *bytes.Buffer {
		buffer := &bytes.Buffer{}
		previous := log.Writer()
		log.SetOutput(buffer)
		ginkgo.DeferCleanup(func() { log.SetOutput(previous) })
		return buffer
	}

	// writeResumeLauncher writes an executable launcher that reads
	// CC_PERMISSION_MODE — the shape ExecLauncherPath accepts.
	writeResumeLauncher := func(dir, name string) string {
		path := filepath.Join(dir, name)
		gomega.Expect(os.WriteFile(path, []byte(
			"#!/bin/sh\nexec claude --permission-mode \"${CC_PERMISSION_MODE:-auto}\" \"$@\"\n",
		), 0o700)).To(gomega.Succeed())
		return path
	}

	// mutableLedger serves rows AND applies patches to them, so a switch can be
	// followed by a resume against the same row.
	mutableLedger := func() *mutableRowLedger {
		return &mutableRowLedger{rows: map[string]LedgerRow{
			resumed: {SessionID: resumed, PermissionMode: "auto"},
		}}
	}

	ginkgo.Describe("fillResumeOptionsFromLedger", func() {
		newSupervisorWithLedger := func(rows map[string]LedgerRow, err error) *supervisor {
			return &supervisor{resumeLedger: fakeLedgerLookup{rows: rows, err: err}}
		}

		ginkgo.DescribeTable("permission mode",
			func(recorded, requested, wantMode string) {
				sup := newSupervisorWithLedger(map[string]LedgerRow{
					resumed: {SessionID: resumed, PermissionMode: recorded},
				}, nil)
				got := sup.fillResumeOptionsFromLedger(context.Background(), resumed, SpawnOptions{
					PermissionMode: requested,
				})
				gomega.Expect(got.PermissionMode).To(gomega.Equal(wantMode))
			},
			ginkgo.Entry("an acceptEdits row resumes acceptEdits", "acceptEdits", "", "acceptEdits"),
			ginkgo.Entry("an auto row resumes auto", "auto", "", "auto"),
			// The narrower modes must be honoured as recorded — falling back to
			// auto would widen them.
			ginkgo.Entry("a default row resumes default", "default", "", "default"),
			ginkgo.Entry("a plan row resumes plan", "plan", "", "plan"),
			ginkgo.Entry("an explicit request value wins over the row", "auto", "acceptEdits", "acceptEdits"),
		)

		ginkgo.It("defaults a missing permission_mode to today's default and logs it", func() {
			logs := captureLog()
			sup := newSupervisorWithLedger(map[string]LedgerRow{resumed: {SessionID: resumed}}, nil)
			got := sup.fillResumeOptionsFromLedger(context.Background(), resumed, SpawnOptions{})
			gomega.Expect(got.PermissionMode).To(gomega.BeEmpty())
			gomega.Expect(childPermissionMode(got)).To(gomega.Equal(DefaultPermissionMode))
			gomega.Expect(logs.String()).To(gomega.ContainSubstring("permission_mode"))
		})

		ginkgo.It("defaults an unknown permission_mode and logs it", func() {
			logs := captureLog()
			sup := newSupervisorWithLedger(map[string]LedgerRow{
				resumed: {SessionID: resumed, PermissionMode: "superuser"},
			}, nil)
			got := sup.fillResumeOptionsFromLedger(context.Background(), resumed, SpawnOptions{})
			gomega.Expect(got.PermissionMode).To(gomega.BeEmpty())
			gomega.Expect(childPermissionMode(got)).To(gomega.Equal(DefaultPermissionMode))
			gomega.Expect(logs.String()).To(gomega.ContainSubstring("superuser"))
		})

		ginkgo.It("defaults a tampered bypassPermissions and never widens", func() {
			logs := captureLog()
			sup := newSupervisorWithLedger(map[string]LedgerRow{
				resumed: {SessionID: resumed, PermissionMode: string(PermissionModeBypassPermissions)},
			}, nil)
			got := sup.fillResumeOptionsFromLedger(context.Background(), resumed, SpawnOptions{})
			gomega.Expect(got.PermissionMode).To(gomega.BeEmpty())
			gomega.Expect(childPermissionMode(got)).To(gomega.Equal(DefaultPermissionMode))
			gomega.Expect(logs.String()).To(gomega.ContainSubstring("bypassPermissions"))
		})

		ginkgo.It("fills the other recorded spawn fields the request left unset", func() {
			launcher := writeResumeLauncher(ginkgo.GinkgoT().TempDir(), "cc-private")
			sup := newSupervisorWithLedger(map[string]LedgerRow{
				resumed: {
					SessionID:      resumed,
					PermissionMode: "acceptEdits",
					AllowedTools:   []string{"Read", "Edit"},
					Launcher:       launcher,
					Model:          "claude-opus-5-6",
					Policy:         "/tmp/policy.json",
					Vault:          "private-personal",
				},
			}, nil)
			got := sup.fillResumeOptionsFromLedger(context.Background(), resumed, SpawnOptions{})
			gomega.Expect(got.AllowedTools).To(gomega.Equal([]string{"Read", "Edit"}))
			gomega.Expect(got.Launcher).To(gomega.Equal(launcher))
			gomega.Expect(got.Model).To(gomega.Equal("claude-opus-5-6"))
			gomega.Expect(got.Policy).To(gomega.Equal("/tmp/policy.json"))
			gomega.Expect(got.Vault).To(gomega.Equal("private-personal"))
		})

		ginkgo.It("ignores a recorded launcher that is not an executable launcher", func() {
			logs := captureLog()
			sup := newSupervisorWithLedger(map[string]LedgerRow{
				resumed: {SessionID: resumed, Launcher: "/nonexistent/cc-tampered"},
			}, nil)
			got := sup.fillResumeOptionsFromLedger(context.Background(), resumed, SpawnOptions{})
			gomega.Expect(got.Launcher).To(gomega.BeEmpty())
			gomega.Expect(logs.String()).To(gomega.ContainSubstring("launcher"))
		})

		// A PTY resume refuses a policy (validatePTYOptions), so the recorded
		// policy must not be filled for one.
		ginkgo.It("does not fill the recorded policy on a PTY resume", func() {
			sup := newSupervisorWithLedger(map[string]LedgerRow{
				resumed: {SessionID: resumed, Policy: "/tmp/policy.json"},
			}, nil)
			got := sup.fillResumeOptionsFromLedger(context.Background(), resumed, SpawnOptions{
				Multiplexer: MultiplexerTmux,
			})
			gomega.Expect(got.Policy).To(gomega.BeEmpty())
		})

		ginkgo.It("keeps explicit request values over the recorded ones", func() {
			sup := newSupervisorWithLedger(map[string]LedgerRow{
				resumed: {
					SessionID:    resumed,
					Launcher:     "/usr/local/bin/cc-old",
					Model:        "old-model",
					AllowedTools: []string{"Read"},
				},
			}, nil)
			got := sup.fillResumeOptionsFromLedger(context.Background(), resumed, SpawnOptions{
				Launcher:     "/usr/local/bin/cc-new",
				Model:        "new-model",
				AllowedTools: []string{"Write"},
			})
			gomega.Expect(got.Launcher).To(gomega.Equal("/usr/local/bin/cc-new"))
			gomega.Expect(got.Model).To(gomega.Equal("new-model"))
			gomega.Expect(got.AllowedTools).To(gomega.Equal([]string{"Write"}))
		})

		ginkgo.It("leaves the options unchanged and logs when the row is missing", func() {
			logs := captureLog()
			sup := newSupervisorWithLedger(map[string]LedgerRow{}, nil)
			got := sup.fillResumeOptionsFromLedger(context.Background(), resumed, SpawnOptions{})
			gomega.Expect(got.PermissionMode).To(gomega.BeEmpty())
			gomega.Expect(logs.String()).To(gomega.ContainSubstring(shortSessionID(resumed)))
		})

		ginkgo.It("leaves the options unchanged and logs when the lookup fails", func() {
			logs := captureLog()
			sup := newSupervisorWithLedger(nil, os.ErrClosed)
			got := sup.fillResumeOptionsFromLedger(context.Background(), resumed, SpawnOptions{})
			gomega.Expect(got.PermissionMode).To(gomega.BeEmpty())
			gomega.Expect(logs.String()).To(gomega.ContainSubstring("lookup"))
		})
	})

	// Asserted on a REAL child process: the argv it was exec'd with.
	ginkgo.Describe("Spawn resume", func() {
		var (
			dir  string
			seen string
		)

		ginkgo.BeforeEach(func() {
			dir = ginkgo.GinkgoT().TempDir()
			seen = filepath.Join(dir, "seen.txt")
			ginkgo.DeferCleanup(func() {
				left, _ := filepath.Glob(
					filepath.Join(os.TempDir(), "claude-wrapper-"+resumed+".mcp.json"),
				)
				for _, path := range left {
					_ = os.Remove(path)
				}
			})
		})

		recorder := func() string {
			path := filepath.Join(dir, "claude")
			script := "#!/bin/sh\n{ for a in \"$@\"; do echo \"ARG=$a\"; done; " +
				"echo \"CC_PERMISSION_MODE=${CC_PERMISSION_MODE-unset}\"; } > '" + seen + ".tmp'\n" +
				"mv '" + seen + ".tmp' '" + seen + "'\n" +
				"printf '%s\\n' '{\"type\":\"system\",\"subtype\":\"init\",\"model\":\"m\",\"permissionMode\":\"auto\"}'\n" +
				"while IFS= read -r line; do printf '%s\\n' '{\"type\":\"result\",\"subtype\":\"success\"}'; done\n"
			gomega.Expect(os.WriteFile(path, []byte(script), 0o700)).To(gomega.Succeed())
			return path
		}

		readSeen := func() []string {
			var lines []string
			gomega.Eventually(func() error {
				content, err := os.ReadFile(seen)
				if err != nil {
					return err
				}
				lines = strings.Split(strings.TrimSpace(string(content)), "\n")
				return nil
			}, "30s").Should(gomega.Succeed())
			return lines
		}

		spawnResume := func(rows map[string]LedgerRow) []string {
			sup := &supervisor{
				ctx:          context.Background(),
				claudeBin:    recorder(),
				now:          libtime.NewCurrentDateTime(),
				selfURL:      "http://localhost:0",
				store:        NewSessionStore(ginkgo.GinkgoT().TempDir()),
				sessions:     map[string]*child{},
				pending:      NewPending(),
				resumeLedger: fakeLedgerLookup{rows: rows},
			}
			session, err := sup.Spawn(context.Background(), SpawnOptions{
				Cwd:    dir,
				Resume: resumed,
			})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(session.ID).To(gomega.Equal(resumed))
			ginkgo.DeferCleanup(func() {
				_ = sup.Stop(context.Background(), session.ID)
			})
			return readSeen()
		}

		ginkgo.It("starts the resumed child in the recorded acceptEdits mode", func() {
			lines := spawnResume(map[string]LedgerRow{
				resumed: {SessionID: resumed, PermissionMode: "acceptEdits"},
			})
			gomega.Expect(indexOf(lines, "ARG=--permission-mode") + 1).
				To(gomega.Equal(indexOf(lines, "ARG=acceptEdits")))
		})

		ginkgo.It("starts the resumed child in the recorded auto mode", func() {
			lines := spawnResume(map[string]LedgerRow{
				resumed: {SessionID: resumed, PermissionMode: "auto"},
			})
			gomega.Expect(indexOf(lines, "ARG=--permission-mode") + 1).
				To(gomega.Equal(indexOf(lines, "ARG=auto")))
		})
	})

	ginkgo.Describe("permission mode switch", func() {
		ginkgo.It("patches permission_mode on the session's ledger row", func() {
			ledger := &rosterLedger{}
			sup := &supervisor{ledger: ledger, sessions: map[string]*child{}}
			c := testChild(sup, "worker-1", "acceptEdits")
			sup.patchLedgerPermissionMode(context.Background(), "worker-1", c)
			gomega.Expect(ledger.patches).To(gomega.HaveLen(1))
			gomega.Expect(string(ledger.patches[0]["permission_mode"])).
				To(gomega.Equal(`"acceptEdits"`))
		})

		// A switch patched the row after the spawn: the last value wins over the
		// spawn-time one when the session is resumed.
		ginkgo.It("resumes the switched mode — the last value wins", func() {
			ledger := mutableLedger()
			sup := &supervisor{ledger: ledger, resumeLedger: ledger, sessions: map[string]*child{}}
			c := testChild(sup, resumed, "acceptEdits")
			sup.patchLedgerPermissionMode(context.Background(), resumed, c)
			got := sup.fillResumeOptionsFromLedger(context.Background(), resumed, SpawnOptions{})
			gomega.Expect(got.PermissionMode).To(gomega.Equal("acceptEdits"))
		})
	})

	ginkgo.Describe("spawn_agent resume", func() {
		ginkgo.It("resumes in the recorded mode and reports the ledger as its source", func() {
			supervisor := &toolSupervisor{live: make(chan Event, 64)}
			ledger := &rosterLedger{}
			server := withAnswerPath(&RosterToolServer{
				Supervisor: supervisor,
				Spawner:    &fakeSpawner{},
				Ledger:     ledger,
				VaultAPI:   &fakeVaultTaskRows{},
				LedgerLookup: fakeLedgerLookup{rows: map[string]LedgerRow{
					resumed: {SessionID: resumed, PermissionMode: "acceptEdits"},
				}},
			})
			reply, err := server.spawnAgent(context.Background(), json.RawMessage(
				`{"resume":"`+resumed+`","interactive":false,"cwd":"/tmp","prompt":"continue"}`,
			), "test-session")
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(supervisor.spawned).To(gomega.HaveLen(1))
			gomega.Expect(supervisor.spawned[0].PermissionMode).To(gomega.Equal("acceptEdits"))
			var decoded map[string]string
			gomega.Expect(json.Unmarshal([]byte(reply), &decoded)).To(gomega.Succeed())
			gomega.Expect(decoded["permission_mode"]).To(gomega.Equal("acceptEdits"))
			gomega.Expect(decoded["permission_mode_source"]).
				To(gomega.Equal(PermissionModeSourceLedger))
		})
	})

	ginkgo.Describe("SpawnOpenHeadless resume", func() {
		// The open route's resume (open_rows / the open endpoint) starts the child
		// in the recorded mode: a worker recorded acceptEdits stays acceptEdits
		// even when the task page carries no shipping flag, and the page's
		// shipping default never overrides a recorded auto.
		ginkgo.DescribeTable("starts the resumed child in the recorded mode",
			func(recorded string, pageShipping bool, wantMode string) {
				dir := ginkgo.GinkgoT().TempDir()
				launcher := writeResumeLauncher(dir, "cc-test")
				supervisor := &toolSupervisor{live: make(chan Event, 64)}
				server := withAnswerPath(&RosterToolServer{
					Supervisor: supervisor,
					Spawner:    &fakeSpawner{},
					Vaults: &fakeVaults{vaults: []Vault{{
						Name: "test-vault", Path: dir, WorkerLauncher: launcher,
					}}},
					VaultAPI: &fakeVaultTaskRows{},
					LedgerLookup: fakeLedgerLookup{rows: map[string]LedgerRow{
						resumed: {SessionID: resumed, PermissionMode: recorded},
					}},
				})
				_, _, err := server.SpawnOpenHeadless(context.Background(), OpenHeadlessRequest{
					Vault:    "test-vault",
					Task:     "Some Task",
					Resume:   resumed,
					Prompt:   "continue",
					Shipping: pageShipping,
				})
				gomega.Expect(err).To(gomega.BeNil())
				gomega.Expect(supervisor.spawned).To(gomega.HaveLen(1))
				gomega.Expect(supervisor.spawned[0].PermissionMode).To(gomega.Equal(wantMode))
			},
			ginkgo.Entry("recorded acceptEdits, no shipping flag", "acceptEdits", false, "acceptEdits"),
			ginkgo.Entry("recorded acceptEdits, page shipping true", "acceptEdits", true, "acceptEdits"),
			ginkgo.Entry("recorded auto, page shipping true", "auto", true, "auto"),
		)
	})

	ginkgo.Describe("applyRecordedResumeConfig", func() {
		ginkgo.It("prefers the recorded launcher, model, policy and vault over derived defaults", func() {
			recorded := writeResumeLauncher(ginkgo.GinkgoT().TempDir(), "cc-recorded")
			server := &RosterToolServer{LedgerLookup: fakeLedgerLookup{rows: map[string]LedgerRow{
				resumed: {
					SessionID:    resumed,
					Launcher:     recorded,
					Model:        "recorded-model",
					Policy:       "/tmp/recorded-policy.json",
					Vault:        "recorded-vault",
					AllowedTools: []string{"Read"},
				},
			}}}
			got := server.applyRecordedResumeConfig(context.Background(), spawnAgentArgs{
				Resume: resumed,
			}, SpawnOptions{
				Launcher:   "/usr/local/bin/cc-derived",
				Model:      "derived-model",
				Policy:     "/tmp/derived-policy.json",
				Vault:      "derived-vault",
				MCPConfigs: []string{"/tmp/mcp.json"},
			})
			gomega.Expect(got.Launcher).To(gomega.Equal(recorded))
			gomega.Expect(got.Model).To(gomega.Equal("recorded-model"))
			gomega.Expect(got.Policy).To(gomega.Equal("/tmp/recorded-policy.json"))
			gomega.Expect(got.Vault).To(gomega.Equal("recorded-vault"))
			gomega.Expect(got.AllowedTools).To(gomega.Equal([]string{"Read"}))
			gomega.Expect(got.MCPConfigs).To(gomega.BeNil())
		})

		ginkgo.It("ignores a recorded launcher that is not an executable launcher", func() {
			logs := captureLog()
			server := &RosterToolServer{LedgerLookup: fakeLedgerLookup{rows: map[string]LedgerRow{
				resumed: {SessionID: resumed, Launcher: "/nonexistent/cc-tampered"},
			}}}
			got := server.applyRecordedResumeConfig(context.Background(), spawnAgentArgs{
				Resume: resumed,
			}, SpawnOptions{Launcher: "/usr/local/bin/cc-derived"})
			gomega.Expect(got.Launcher).To(gomega.Equal("/usr/local/bin/cc-derived"))
			gomega.Expect(logs.String()).To(gomega.ContainSubstring("launcher"))
		})

		// The vault-family guard ran on the REQUEST's vault; a recorded vault from
		// another family must not bypass it.
		ginkgo.It("ignores a recorded vault outside this daemon's family", func() {
			logs := captureLog()
			server := &RosterToolServer{
				OwnVault: DaemonVault{Name: "private-personal"},
				LedgerLookup: fakeLedgerLookup{rows: map[string]LedgerRow{
					resumed: {SessionID: resumed, Vault: "seibert-personal"},
				}},
			}
			got := server.applyRecordedResumeConfig(context.Background(), spawnAgentArgs{
				Resume: resumed,
			}, SpawnOptions{Vault: "private-personal"})
			gomega.Expect(got.Vault).To(gomega.Equal("private-personal"))
			gomega.Expect(logs.String()).To(gomega.ContainSubstring("family"))
		})

		ginkgo.It("keeps the values the request named explicitly", func() {
			recorded := writeResumeLauncher(ginkgo.GinkgoT().TempDir(), "cc-recorded")
			server := &RosterToolServer{LedgerLookup: fakeLedgerLookup{rows: map[string]LedgerRow{
				resumed: {
					SessionID:    resumed,
					Launcher:     recorded,
					Model:        "recorded-model",
					Policy:       "/tmp/recorded-policy.json",
					Vault:        "recorded-vault",
					AllowedTools: []string{"Read"},
				},
			}}}
			got := server.applyRecordedResumeConfig(context.Background(), spawnAgentArgs{
				Resume:       resumed,
				Launcher:     "/usr/local/bin/cc-requested",
				Model:        "requested-model",
				Policy:       "/tmp/requested-policy.json",
				Vault:        "requested-vault",
				AllowedTools: []string{"Write"},
			}, SpawnOptions{
				Launcher:     "/usr/local/bin/cc-requested",
				Model:        "requested-model",
				Policy:       "/tmp/requested-policy.json",
				Vault:        "requested-vault",
				AllowedTools: []string{"Write"},
			})
			gomega.Expect(got.Launcher).To(gomega.Equal("/usr/local/bin/cc-requested"))
			gomega.Expect(got.Model).To(gomega.Equal("requested-model"))
			gomega.Expect(got.Policy).To(gomega.Equal("/tmp/requested-policy.json"))
			gomega.Expect(got.Vault).To(gomega.Equal("requested-vault"))
			gomega.Expect(got.AllowedTools).To(gomega.Equal([]string{"Write"}))
		})

		ginkgo.It("keeps the derived defaults when the lookup fails", func() {
			server := &RosterToolServer{LedgerLookup: fakeLedgerLookup{err: os.ErrClosed}}
			got := server.applyRecordedResumeConfig(context.Background(), spawnAgentArgs{
				Resume: resumed,
			}, SpawnOptions{Launcher: "/usr/local/bin/cc-derived"})
			gomega.Expect(got.Launcher).To(gomega.Equal("/usr/local/bin/cc-derived"))
		})
	})

	ginkgo.Describe("resume patch", func() {
		ginkgo.It("does not write the default mode over the recorded one on a lookup failure", func() {
			supervisor := &toolSupervisor{live: make(chan Event, 64)}
			ledger := &rosterLedger{}
			server := withAnswerPath(&RosterToolServer{
				Supervisor:   supervisor,
				Spawner:      &fakeSpawner{},
				Ledger:       ledger,
				VaultAPI:     &fakeVaultTaskRows{},
				LedgerLookup: fakeLedgerLookup{err: os.ErrClosed},
			})
			_, err := server.spawnAgent(context.Background(), json.RawMessage(
				`{"resume":"`+resumed+`","interactive":false,"cwd":"/tmp","prompt":"continue"}`,
			), "test-session")
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(ledger.patches).To(gomega.HaveLen(1))
			_, carries := ledger.patches[0]["permission_mode"]
			gomega.Expect(carries).To(gomega.BeFalse())
		})

		ginkgo.It("patches the configuration a resume names explicitly", func() {
			supervisor := &toolSupervisor{live: make(chan Event, 64)}
			ledger := &rosterLedger{}
			server := withAnswerPath(&RosterToolServer{
				Supervisor: supervisor,
				Spawner:    &fakeSpawner{},
				Ledger:     ledger,
				VaultAPI:   &fakeVaultTaskRows{},
				LedgerLookup: fakeLedgerLookup{rows: map[string]LedgerRow{
					resumed: {SessionID: resumed, PermissionMode: "auto"},
				}},
			})
			_, err := server.spawnAgent(context.Background(), json.RawMessage(
				`{"resume":"`+resumed+`","interactive":false,"cwd":"/tmp","prompt":"continue",`+
					`"model":"claude-opus-5-6","policy":"/tmp/p.json","allowed_tools":["Read"]}`,
			), "test-session")
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(ledger.patches).To(gomega.HaveLen(1))
			gomega.Expect(string(ledger.patches[0]["model"])).To(gomega.Equal(`"claude-opus-5-6"`))
			gomega.Expect(string(ledger.patches[0]["policy"])).To(gomega.Equal(`"/tmp/p.json"`))
			gomega.Expect(string(ledger.patches[0]["allowed_tools"])).To(gomega.Equal(`["Read"]`))
		})
	})

	ginkgo.Describe("recordSpawn", func() {
		ginkgo.It("records the spawn configuration and no environment value", func() {
			dir := ginkgo.GinkgoT().TempDir()
			launcher := filepath.Join(dir, "cc-test")
			gomega.Expect(os.WriteFile(launcher, []byte(
				"#!/bin/sh\nexec claude --permission-mode \"${CC_PERMISSION_MODE:-auto}\" \"$@\"\n",
			), 0o700)).To(gomega.Succeed())
			supervisor := &toolSupervisor{live: make(chan Event, 64)}
			ledger := &rosterLedger{}
			server := withAnswerPath(&RosterToolServer{
				Supervisor: supervisor,
				Spawner:    &fakeSpawner{},
				Ledger:     ledger,
				Vaults: &fakeVaults{vaults: []Vault{{
					Name: "test-vault", Path: dir, WorkerLauncher: launcher,
				}}},
				VaultAPI: &fakeVaultTaskRows{},
			})
			_, err := server.spawnAgent(context.Background(), json.RawMessage(
				`{"shipping":true,"interactive":false,"vault":"test-vault",`+
					`"task":"Some Task","model":"claude-opus-5-6","policy":"/tmp/p.json",`+
					`"allowed_tools":["Read"],"env":{"SECRET_TOKEN":"s3cr3t-value"}}`,
			), "test-session")
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(ledger.posted).To(gomega.HaveLen(1))
			row := ledger.posted[0]
			gomega.Expect(row.PermissionMode).To(gomega.Equal(ShippingPermissionMode))
			gomega.Expect(row.Launcher).To(gomega.Equal(launcher))
			gomega.Expect(row.Model).To(gomega.Equal("claude-opus-5-6"))
			gomega.Expect(row.Policy).To(gomega.Equal("/tmp/p.json"))
			gomega.Expect(row.Task).To(gomega.Equal("Some Task"))
			gomega.Expect(row.Vault).To(gomega.Equal("test-vault"))
			gomega.Expect(row.AllowedTools).To(gomega.Equal([]string{"Read"}))
			encoded, err := json.Marshal(row)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(string(encoded)).NotTo(gomega.ContainSubstring("s3cr3t-value"))
			gomega.Expect(string(encoded)).NotTo(gomega.ContainSubstring("SECRET_TOKEN"))
		})
	})
})

// mutableRowLedger serves rows and applies patches to them, so a switch can be
// followed by a resume against the same row.
type mutableRowLedger struct {
	rows    map[string]LedgerRow
	patches []LedgerPatch
}

func (l *mutableRowLedger) Rows(context.Context) ([]LedgerRow, error) { return nil, nil }

func (l *mutableRowLedger) Post(context.Context, string, LedgerRow) error { return nil }

func (l *mutableRowLedger) Patch(
	_ context.Context,
	sessionID string,
	patch LedgerPatch,
) error {
	l.patches = append(l.patches, patch)
	row := l.rows[sessionID]
	if raw, ok := patch["permission_mode"]; ok {
		var mode string
		if err := json.Unmarshal(raw, &mode); err == nil {
			row.PermissionMode = mode
		}
	}
	l.rows[sessionID] = row
	return nil
}

func (l *mutableRowLedger) Lookup(_ context.Context, sessionID string) (*LedgerRow, error) {
	row, ok := l.rows[sessionID]
	if !ok {
		return nil, nil
	}
	return &row, nil
}
