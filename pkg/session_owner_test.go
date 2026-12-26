// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fakeOwnerPages answers ListAll from a fixed kind -> rows map.
type fakeOwnerPages struct {
	rows map[string][]VaultAPIRow
	err  error
}

func (f *fakeOwnerPages) ListAll(_ context.Context, kind string) ([]VaultAPIRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.rows[kind], nil
}

// fakeOwnerLedger answers Lookup from a fixed session -> row map.
type fakeOwnerLedger struct {
	rows map[string]*LedgerRow
	err  error
}

func (f *fakeOwnerLedger) Lookup(_ context.Context, sessionID string) (*LedgerRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.rows[sessionID], nil
}

// fakeOwnerResolver answers ResolveOwner and ManagerOwner from fixed maps.
type fakeOwnerResolver struct {
	mu         sync.Mutex
	owners     map[string]string
	managers   map[string]string
	managerErr error
}

func (f *fakeOwnerResolver) ResolveOwner(_ context.Context, sessionID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if owner, ok := f.owners[sessionID]; ok {
		return owner
	}
	return ObservedOwnerFleet
}

func (f *fakeOwnerResolver) ManagerOwner(_ context.Context, sessionID string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.managerErr != nil {
		return "", false, f.managerErr
	}
	owner, ok := f.managers[sessionID]
	return owner, ok, nil
}

// setManager records sessionID as a manager with owner, safe to call while the
// writer goroutine reads the resolver.
func (f *fakeOwnerResolver) setManager(sessionID, owner string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.managers == nil {
		f.managers = map[string]string{}
	}
	f.managers[sessionID] = owner
}

var _ = ginkgo.Describe("SessionOwnerResolver", func() {
	ginkgo.It("resolves a goal page stamp to goal:<title>", func() {
		resolver := NewSessionOwnerResolver(&fakeOwnerPages{rows: map[string][]VaultAPIRow{
			"goal": {{Title: "Goal One", SessionID: "mgr-1"}},
		}}, nil)
		gomega.Expect(resolver.ResolveOwner(context.Background(), "mgr-1")).To(gomega.Equal("goal:Goal One"))
	})

	ginkgo.It("resolves a topic page stamp to topic:<title>", func() {
		resolver := NewSessionOwnerResolver(&fakeOwnerPages{rows: map[string][]VaultAPIRow{
			"topic": {{Title: "Topic One", SessionID: "mgr-1"}},
		}}, nil)
		gomega.Expect(resolver.ResolveOwner(context.Background(), "mgr-1")).To(gomega.Equal("topic:Topic One"))
	})

	ginkgo.It("resolves a task page stamp to its first declared goal", func() {
		resolver := NewSessionOwnerResolver(&fakeOwnerPages{rows: map[string][]VaultAPIRow{
			"task": {{Title: "Some Task", SessionID: "worker-1", Goals: []string{"[[Goal One]]"}}},
		}}, nil)
		gomega.Expect(resolver.ResolveOwner(context.Background(), "worker-1")).To(gomega.Equal("goal:Goal One"))
	})

	ginkgo.It("walks the spawn ledger chain to the spawner's goal", func() {
		resolver := NewSessionOwnerResolver(
			&fakeOwnerPages{rows: map[string][]VaultAPIRow{
				"goal": {{Title: "Goal One", SessionID: "mgr-1"}},
			}},
			&fakeOwnerLedger{rows: map[string]*LedgerRow{
				"worker-1": {SessionID: "worker-1", SpawnerSessionID: "mgr-1", Cwd: "/vaults/v/25 Tasks"},
				"mgr-1":    {SessionID: "mgr-1", Cwd: "/vaults/v/24 Goals"},
			}},
		)
		gomega.Expect(resolver.ResolveOwner(context.Background(), "worker-1")).To(gomega.Equal("goal:Goal One"))
	})

	ginkgo.It("walks to a spawner that has no ledger row of its own", func() {
		resolver := NewSessionOwnerResolver(
			&fakeOwnerPages{rows: map[string][]VaultAPIRow{
				"goal": {{Title: "Goal One", SessionID: "mgr-1"}},
			}},
			&fakeOwnerLedger{rows: map[string]*LedgerRow{
				"worker-1": {SessionID: "worker-1", SpawnerSessionID: "mgr-1"},
			}},
		)
		gomega.Expect(resolver.ResolveOwner(context.Background(), "worker-1")).To(gomega.Equal("goal:Goal One"))
	})

	ginkgo.It("returns empty on a ledger read error rather than fleet", func() {
		resolver := NewSessionOwnerResolver(
			&fakeOwnerPages{},
			&fakeOwnerLedger{err: os.ErrClosed},
		)
		gomega.Expect(resolver.ResolveOwner(context.Background(), "worker-1")).To(gomega.BeEmpty())
	})

	ginkgo.It("returns empty on a vault read error rather than fleet", func() {
		resolver := NewSessionOwnerResolver(
			&fakeOwnerPages{err: os.ErrClosed},
			&fakeOwnerLedger{rows: map[string]*LedgerRow{}},
		)
		gomega.Expect(resolver.ResolveOwner(context.Background(), "worker-1")).To(gomega.BeEmpty())
	})

	ginkgo.It("falls back to fleet when nothing names a subject", func() {
		resolver := NewSessionOwnerResolver(&fakeOwnerPages{}, nil)
		gomega.Expect(resolver.ResolveOwner(context.Background(), "worker-1")).To(gomega.Equal("fleet"))
	})

	ginkgo.It("reads a manager's owner from its worker-manager registration", func() {
		resolver := NewSessionOwnerResolver(&fakeOwnerPages{}, nil)
		resolver.register = func(sessionID string) (string, string) {
			if sessionID == "mgr-1" {
				return "Topic One", "topic"
			}
			return "", ""
		}
		owner, ok, err := resolver.ManagerOwner(context.Background(), "mgr-1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(owner).To(gomega.Equal("topic:Topic One"))
	})

	ginkgo.It("reads a fleet manager's owner from its fleet registration", func() {
		resolver := NewSessionOwnerResolver(&fakeOwnerPages{}, nil)
		resolver.register = func(sessionID string) (string, string) {
			if sessionID == "fleet-1" {
				return "Fleet Manager", "fleet"
			}
			return "", ""
		}
		owner, ok, err := resolver.ManagerOwner(context.Background(), "fleet-1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(owner).To(gomega.Equal("fleet"))
	})

	ginkgo.It("reads a manager's owner from a goal page stamp", func() {
		resolver := NewSessionOwnerResolver(&fakeOwnerPages{rows: map[string][]VaultAPIRow{
			"goal": {{Title: "Goal One", SessionID: "mgr-1"}},
		}}, nil)
		owner, ok, err := resolver.ManagerOwner(context.Background(), "mgr-1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(owner).To(gomega.Equal("goal:Goal One"))
	})

	ginkgo.It("returns an error on a vault read error rather than not-a-manager", func() {
		resolver := NewSessionOwnerResolver(&fakeOwnerPages{err: os.ErrClosed}, nil)
		_, ok, err := resolver.ManagerOwner(context.Background(), "mgr-1")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("confers a spawner's owner only within one vault", func() {
		resolver := NewSessionOwnerResolver(
			&fakeOwnerPages{rows: map[string][]VaultAPIRow{
				"goal": {{Title: "Goal One", SessionID: "mgr-1"}},
			}},
			&fakeOwnerLedger{rows: map[string]*LedgerRow{
				"mgr-1": {SessionID: "mgr-1", Cwd: "/Users/x/vaults/private-personal/24 Goals"},
			}},
		)
		gomega.Expect(resolver.SpawnOwner(
			context.Background(), "mgr-1", "/Users/x/vaults/private-personal/25 Tasks",
		)).To(gomega.Equal("goal:Goal One"))
		gomega.Expect(resolver.SpawnOwner(
			context.Background(), "mgr-1", "/Users/x/vaults/seibert-personal/25 Tasks",
		)).To(gomega.Equal("fleet"))
	})

	ginkgo.It("returns empty from SpawnOwner on a ledger read error", func() {
		resolver := NewSessionOwnerResolver(&fakeOwnerPages{}, &fakeOwnerLedger{err: os.ErrClosed})
		gomega.Expect(resolver.SpawnOwner(
			context.Background(), "mgr-1", "/vaults/v/25 Tasks",
		)).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("ObservedRecord owner", func() {
	ginkgo.It("carries the session's owner in the derived record", func() {
		record := buildObservedRecord(Session{
			ID: "abc", State: StateGenerating, Mode: "headless", Role: "agent",
			Owner: "goal:Goal One",
		}, "", "")
		gomega.Expect(record.Role).To(gomega.Equal("worker"))
		gomega.Expect(record.Owner).To(gomega.Equal("goal:Goal One"))
	})

	ginkgo.It("carries role and owner in a tab record", func() {
		record := BuildTabObservedRecord("tab-1", TabRecordInputs{
			Role: RoleManager, Owner: "topic:Topic One",
		})
		gomega.Expect(record.Role).To(gomega.Equal("manager"))
		gomega.Expect(record.Owner).To(gomega.Equal("topic:Topic One"))
	})
})

var _ = ginkgo.Describe("TabRecordWriter identity", func() {
	writeTab := func(heartbeatDir string) {
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"busy","at":"2026-12-13T09:41:11.123456Z"}`)
	}

	newTabWriter := func(
		writer SessionRecordWriter,
		opts ...TabRecordWriterOption,
	) (*TabRecordWriter, context.CancelFunc, chan error) {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "busy", Entrypoint: "cli",
		})
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTab(heartbeatDir)
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), nil, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			heartbeatDir, attentionDir,
			append([]TabRecordWriterOption{
				WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, 5*time.Millisecond),
			}, opts...)...,
		)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- tabWriter.Run(ctx) }()
		return tabWriter, cancel, done
	}

	ginkgo.It("a hand-opened tab's first post carries worker and operator", func() {
		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		_, cancel, done := newTabWriter(
			writer,
			WithTabRecordLedger(&fakeTabLedgerLookup{rows: map[string]*LedgerRow{}}),
		)
		defer func() {
			cancel()
			gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
		}()

		gomega.Eventually(func() []recordedPost {
			return writer.snapshot()
		}, time.Second, 5*time.Millisecond).ShouldNot(gomega.BeEmpty())
		// The FIRST post carries both fields — never a role-less record for a tab
		// whose ledger lookup answers 404.
		gomega.Expect(writer.snapshot()[0].record.Role).To(gomega.Equal("worker"))
		gomega.Expect(writer.snapshot()[0].record.Owner).To(gomega.Equal("operator"))
	})

	ginkgo.It("a spawned tab's first post carries both fields when the ledger answers 404", func() {
		spawns := NewTabSpawnDirectory()
		spawns.Record("tab-1", RoleHuman, ObservedOwnerOperator)
		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		_, cancel, done := newTabWriter(
			writer,
			WithTabRecordLedger(&fakeTabLedgerLookup{rows: map[string]*LedgerRow{}}),
			WithTabSpawnDirectory(spawns),
		)
		defer func() {
			cancel()
			gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
		}()

		gomega.Eventually(func() []recordedPost {
			return writer.snapshot()
		}, time.Second, 5*time.Millisecond).ShouldNot(gomega.BeEmpty())
		first := writer.snapshot()[0].record
		gomega.Expect(first.Role).To(gomega.Equal("worker"))
		gomega.Expect(first.Owner).To(gomega.Equal("operator"))
	})

	ginkgo.It("a manager tab's first post carries manager and its goal owner when the ledger answers 404", func() {
		spawns := NewTabSpawnDirectory()
		spawns.Record("tab-1", RoleManager, "goal:Goal One")
		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		_, cancel, done := newTabWriter(
			writer,
			WithTabRecordLedger(&fakeTabLedgerLookup{rows: map[string]*LedgerRow{}}),
			WithTabSpawnDirectory(spawns),
		)
		defer func() {
			cancel()
			gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
		}()

		gomega.Eventually(func() []recordedPost {
			return writer.snapshot()
		}, time.Second, 5*time.Millisecond).ShouldNot(gomega.BeEmpty())
		first := writer.snapshot()[0].record
		gomega.Expect(first.Role).To(gomega.Equal("manager"))
		gomega.Expect(first.Owner).To(gomega.Equal("goal:Goal One"))
	})

	ginkgo.It("updates a running tab's role and owner when it becomes a manager after start", func() {
		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		_, cancel, done := newTabWriter(
			writer,
			WithTabRecordLedger(&fakeTabLedgerLookup{rows: map[string]*LedgerRow{}}),
			WithTabRecordOwnerResolver(&fakeOwnerResolver{
				managers: map[string]string{"tab-1": "goal:Goal One"},
			}),
		)
		defer func() {
			cancel()
			gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
		}()

		gomega.Eventually(func() []recordedPost {
			return writer.snapshot()
		}, time.Second, 5*time.Millisecond).ShouldNot(gomega.BeEmpty())
		first := writer.snapshot()[0].record
		gomega.Expect(first.Role).To(gomega.Equal("manager"))
		gomega.Expect(first.Owner).To(gomega.Equal("goal:Goal One"))
	})

	ginkgo.It("re-resolves a cached idle tab's identity when it becomes a manager", func() {
		resolver := &fakeOwnerResolver{}
		writer := &recordingRecordWriter{seen: make(chan struct{}, 64)}
		_, cancel, done := newTabWriter(
			writer,
			WithTabRecordLedger(&fakeTabLedgerLookup{rows: map[string]*LedgerRow{}}),
			WithTabRecordOwnerResolver(resolver),
		)
		defer func() {
			cancel()
			gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
		}()

		gomega.Eventually(func() string {
			for _, post := range writer.snapshot() {
				if post.record.Role != "" {
					return post.record.Role + "/" + post.record.Owner
				}
			}
			return ""
		}, time.Second, 5*time.Millisecond).Should(gomega.Equal("worker/operator"))

		resolver.setManager("tab-1", "goal:Goal One")

		gomega.Eventually(func() string {
			snapshot := writer.snapshot()
			if len(snapshot) == 0 {
				return ""
			}
			last := snapshot[len(snapshot)-1].record
			return last.Role + "/" + last.Owner
		}, time.Second, 5*time.Millisecond).Should(gomega.Equal("manager/goal:Goal One"))
	})

	ginkgo.It("omits role and owner while the manager lookup fails instead of posting worker/operator", func() {
		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		_, cancel, done := newTabWriter(
			writer,
			WithTabRecordLedger(&fakeTabLedgerLookup{rows: map[string]*LedgerRow{}}),
			WithTabRecordOwnerResolver(&fakeOwnerResolver{managerErr: os.ErrClosed}),
		)
		defer func() {
			cancel()
			gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
		}()

		gomega.Eventually(func() []recordedPost {
			return writer.snapshot()
		}, time.Second, 5*time.Millisecond).ShouldNot(gomega.BeEmpty())
		for _, post := range writer.snapshot() {
			gomega.Expect(post.record.Role).To(gomega.BeEmpty())
			gomega.Expect(post.record.Owner).To(gomega.BeEmpty())
		}
	})
})

var _ = ginkgo.Describe("spawn directory resume", func() {
	ginkgo.It("records a fresh tab spawn and records nothing for a resume", func() {
		spawns := NewTabSpawnDirectory()
		spawner := &tabSpawner{spawnDirectory: spawns}
		result := &TabSpawnResult{SessionID: "tab-1", Role: RoleHuman}
		spawner.recordSpawn(context.Background(), TabSpawnRequest{}, result)
		role, owner, ok := spawns.Lookup("tab-1")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(role).To(gomega.Equal(RoleHuman))
		gomega.Expect(owner).To(gomega.Equal(ObservedOwnerOperator))

		resumed := &TabSpawnResult{SessionID: "tab-2", Role: RoleHuman}
		spawner.recordSpawn(
			context.Background(),
			TabSpawnRequest{Resume: "tab-2", SpawnerSessionID: "caller-1"},
			resumed,
		)
		_, _, ok = spawns.Lookup("tab-2")
		gomega.Expect(ok).To(gomega.BeFalse(), "a resume must not record the restart caller's identity")
	})

	ginkgo.It("records a fresh open and records nothing for a resume", func() {
		spawns := NewTabSpawnDirectory()
		opener := &openTabOpener{spawnDirectory: spawns}
		opener.recordSpawn(
			context.Background(),
			OpenTabRequest{Role: RoleManager, Kind: OpenKindGoal, Subject: "Goal One"},
			"tab-1",
		)
		role, owner, ok := spawns.Lookup("tab-1")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(role).To(gomega.Equal(RoleManager))
		gomega.Expect(owner).To(gomega.Equal("goal:Goal One"))

		opener.recordSpawn(
			context.Background(),
			OpenTabRequest{
				Role: RoleHuman, Kind: OpenKindTask, Subject: "Some Task", Resume: "tab-2",
			},
			"tab-2",
		)
		_, _, ok = spawns.Lookup("tab-2")
		gomega.Expect(ok).To(gomega.BeFalse(), "a resume must not record the open request's identity")
	})
})

// fakeSpawnOwnerResolver answers SpawnOwner per spawner and records the cwd the
// retry passed, so a spec can assert the one-vault rule reached the resolver.
type fakeSpawnOwnerResolver struct {
	owners  map[string]string
	lastCwd string
}

func (f *fakeSpawnOwnerResolver) ResolveOwner(context.Context, string) string {
	return "resolver-called"
}

func (f *fakeSpawnOwnerResolver) ManagerOwner(context.Context, string) (string, bool, error) {
	return "", false, nil
}

func (f *fakeSpawnOwnerResolver) SpawnOwner(
	_ context.Context, spawnerSessionID, cwd string,
) string {
	f.lastCwd = cwd
	if strings.HasSuffix(cwd, "/other/25 Tasks") {
		return ObservedOwnerFleet
	}
	if owner, ok := f.owners[spawnerSessionID]; ok {
		return owner
	}
	return ObservedOwnerFleet
}

var _ = ginkgo.Describe("poster owner retry", func() {
	ginkgo.It("applies the one-vault rule when resolving a fresh spawn's owner", func() {
		resolver := &fakeSpawnOwnerResolver{owners: map[string]string{"mgr-1": "goal:Goal One"}}
		writer := &recordingSessionRecordWriter{}
		c := &child{
			ctx:              context.Background(),
			id:               "w-1",
			ownerResolver:    resolver,
			ownerSourceID:    "mgr-1",
			ownerFromSpawner: true,
			session:          Session{ID: "w-1", Cwd: "/Users/x/vaults/private-personal/25 Tasks"},
			recordWriter:     writer,
			recordToken:      "tok",
		}
		c.postRecord(ObservedRecord{SessionID: "w-1"})
		gomega.Expect(resolver.lastCwd).To(gomega.Equal("/Users/x/vaults/private-personal/25 Tasks"))
		gomega.Expect(writer.snapshot()[0].Owner).To(gomega.Equal("goal:Goal One"))

		otherWriter := &recordingSessionRecordWriter{}
		other := &child{
			ctx:              context.Background(),
			id:               "w-2",
			ownerResolver:    resolver,
			ownerSourceID:    "mgr-1",
			ownerFromSpawner: true,
			session:          Session{ID: "w-2", Cwd: "/Users/x/vaults/other/25 Tasks"},
			recordWriter:     otherWriter,
			recordToken:      "tok",
		}
		other.postRecord(ObservedRecord{SessionID: "w-2"})
		gomega.Expect(otherWriter.snapshot()[0].Owner).To(gomega.Equal("fleet"))
	})

	ginkgo.It("resolves a resumed session's owner from the session itself", func() {
		resolver := &fakeSpawnOwnerResolver{owners: map[string]string{"w-1": "goal:Resumed Goal"}}
		writer := &recordingSessionRecordWriter{}
		c := &child{
			ctx:           context.Background(),
			id:            "w-1",
			ownerResolver: resolver,
			ownerSourceID: "w-1",
			session:       Session{ID: "w-1"},
			recordWriter:  writer,
			recordToken:   "tok",
		}
		c.postRecord(ObservedRecord{SessionID: "w-1"})
		gomega.Expect(writer.snapshot()[0].Owner).To(gomega.Equal("resolver-called"))
	})
})

var _ = ginkgo.Describe("headless spawn record identity", func() {
	ginkgo.It("posts role and owner in the first record of a wrapper-spawned headless worker", func() {
		ctx := context.Background()
		dir := ginkgo.GinkgoT().TempDir()
		store := NewSessionStore(filepath.Join(dir, "sessions"))

		attention := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer attention.Close()

		childPath := filepath.Join(dir, "echo-child.sh")
		script := "#!/bin/sh\n" +
			"printf '%s\\n' '{\"type\":\"system\",\"subtype\":\"init\",\"model\":\"m\",\"permissionMode\":\"auto\"}'\n" +
			"while IFS= read -r line; do\n" +
			"  printf '%s\\n' '{\"type\":\"result\",\"subtype\":\"success\"}'\n" +
			"done\n"
		gomega.Expect(os.WriteFile(childPath, []byte(script), 0o700)).To(gomega.Succeed())

		writer := &recordingSessionRecordWriter{seen: make(chan struct{}, 8)}
		sup := &supervisor{
			ctx:           ctx,
			claudeBin:     childPath,
			now:           libtime.NewCurrentDateTime(),
			selfURL:       "http://localhost:0",
			store:         store,
			sessions:      map[string]*child{},
			pending:       NewPending(),
			attentionURL:  attention.URL,
			recordWriter:  writer,
			ownerResolver: &fakeOwnerResolver{owners: map[string]string{"mgr-1": "goal:Goal One"}},
		}
		session, err := sup.Spawn(ctx, SpawnOptions{
			Cwd:              dir,
			Mode:             "headless",
			Role:             RoleAgent,
			SpawnerSessionID: "mgr-1",
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		ginkgo.DeferCleanup(func() {
			sup.mutex.RLock()
			c := sup.sessions[session.ID]
			sup.mutex.RUnlock()
			if c == nil || c.pid <= 0 {
				return
			}
			_ = syscall.Kill(-c.pid, syscall.SIGKILL)
		})

		gomega.Eventually(func() []ObservedRecord {
			return writer.snapshot()
		}, "5s").ShouldNot(gomega.BeEmpty())
		first := writer.snapshot()[0]
		gomega.Expect(first.Role).To(gomega.Equal("worker"))
		gomega.Expect(first.Owner).To(gomega.Equal("goal:Goal One"))
	})
})

// compactOwnerPages adds the compact index reader to fakeOwnerPages and counts
// both read shapes, so a spec can prove the compact reader is preferred.
type compactOwnerPages struct {
	fakeOwnerPages
	compactCalls int
	listAllCalls int
	compactErr   error
	fields       map[string][]string
}

func (c *compactOwnerPages) ListAll(ctx context.Context, kind string) ([]VaultAPIRow, error) {
	c.listAllCalls++
	return c.fakeOwnerPages.ListAll(ctx, kind)
}

func (c *compactOwnerPages) ListIndexFieldsAt(
	_ context.Context, kind string, fields []string,
) ([]IndexRow, time.Time, error) {
	c.compactCalls++
	if c.fields == nil {
		c.fields = map[string][]string{}
	}
	c.fields[kind] = append([]string(nil), fields...)
	if c.compactErr != nil {
		return nil, time.Time{}, c.compactErr
	}
	return IndexRowsFromVaultRows(c.rows[kind]), time.Now(), nil
}

var _ = ginkgo.Describe("SessionOwnerResolver compact index read", func() {
	ginkgo.It("resolves a task page stamp through the compact reader without ListAll", func() {
		pages := &compactOwnerPages{fakeOwnerPages: fakeOwnerPages{rows: map[string][]VaultAPIRow{
			"task": {{Title: "Some Task", SessionID: "worker-1", Goals: []string{"[[Goal One]]"}}},
		}}}
		resolver := NewSessionOwnerResolver(pages, nil)

		gomega.Expect(resolver.ResolveOwner(context.Background(), "worker-1")).To(gomega.Equal("goal:Goal One"))
		gomega.Expect(pages.compactCalls).To(gomega.Equal(1))
		gomega.Expect(pages.listAllCalls).To(gomega.Equal(0))
		gomega.Expect(pages.fields["task"]).To(gomega.Equal(VaultIndexFields("task")))
		gomega.Expect(pages.fields["task"]).To(gomega.ContainElements(
			"claude_session_id", "title", "goals"))
	})

	ginkgo.It("resolves a goal page stamp through the compact reader without ListAll", func() {
		pages := &compactOwnerPages{fakeOwnerPages: fakeOwnerPages{rows: map[string][]VaultAPIRow{
			"goal": {{Title: "Goal One", SessionID: "mgr-1"}},
		}}}
		resolver := NewSessionOwnerResolver(pages, nil)

		gomega.Expect(resolver.ResolveOwner(context.Background(), "mgr-1")).To(gomega.Equal("goal:Goal One"))
		gomega.Expect(pages.compactCalls).To(gomega.Equal(2))
		gomega.Expect(pages.listAllCalls).To(gomega.Equal(0))
		gomega.Expect(pages.fields["goal"]).To(gomega.Equal(VaultIndexFields("goal")))
		gomega.Expect(pages.fields["goal"]).To(gomega.ContainElements("claude_session_id", "title"))
	})

	ginkgo.It("falls back to ListAll on an unknown projection field", func() {
		pages := &compactOwnerPages{
			fakeOwnerPages: fakeOwnerPages{rows: map[string][]VaultAPIRow{
				"task": {{Title: "Some Task", SessionID: "worker-1", Goals: []string{"[[Goal One]]"}}},
			}},
			compactErr: ErrVaultAPIUnknownField,
		}
		resolver := NewSessionOwnerResolver(pages, nil)

		gomega.Expect(resolver.ResolveOwner(context.Background(), "worker-1")).To(gomega.Equal("goal:Goal One"))
		gomega.Expect(pages.compactCalls).To(gomega.Equal(1))
		gomega.Expect(pages.listAllCalls).To(gomega.Equal(1))
	})

	ginkgo.It("falls back to ListAll when the projection is unsupported", func() {
		pages := &compactOwnerPages{
			fakeOwnerPages: fakeOwnerPages{rows: map[string][]VaultAPIRow{
				"topic": {{Title: "Topic One", SessionID: "mgr-1"}},
			}},
			compactErr: ErrVaultAPIFilterUnsupported,
		}
		resolver := NewSessionOwnerResolver(pages, nil)

		gomega.Expect(resolver.ResolveOwner(context.Background(), "mgr-1")).To(gomega.Equal("topic:Topic One"))
		gomega.Expect(pages.compactCalls).To(gomega.Equal(3))
		gomega.Expect(pages.listAllCalls).To(gomega.Equal(3))
	})

	ginkgo.It("returns empty on a compact read error rather than falling back to fleet", func() {
		pages := &compactOwnerPages{
			fakeOwnerPages: fakeOwnerPages{},
			compactErr:     os.ErrClosed,
		}
		resolver := NewSessionOwnerResolver(pages, &fakeOwnerLedger{rows: map[string]*LedgerRow{}})

		gomega.Expect(resolver.ResolveOwner(context.Background(), "worker-1")).To(gomega.BeEmpty())
		gomega.Expect(pages.listAllCalls).To(gomega.Equal(0))
	})
})
