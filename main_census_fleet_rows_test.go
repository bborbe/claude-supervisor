// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/declaredwait"
)

// censusFakeVaultAPI answers the flagged rows source with fixed task rows and
// fails the page read for the ids in pageErr.
type censusFakeVaultAPI struct {
	tasks   []pkg.VaultAPIRow
	pageErr map[string]error
}

func (c censusFakeVaultAPI) List(_ context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	if kind == "task" {
		return c.tasks, nil
	}
	return nil, nil
}

func (c censusFakeVaultAPI) ListAll(ctx context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	return c.List(ctx, kind)
}

func (c censusFakeVaultAPI) ListFields(
	ctx context.Context, kind string, _ []string,
) ([]pkg.VaultAPIRow, error) {
	return c.List(ctx, kind)
}

func (c censusFakeVaultAPI) ListRunning(_ context.Context, _ string) ([]pkg.VaultAPIRow, error) {
	return nil, nil
}

func (c censusFakeVaultAPI) Page(_ context.Context, _, id, _ string) (pkg.VaultAPIPage, error) {
	if err := c.pageErr[id]; err != nil {
		return pkg.VaultAPIPage{}, err
	}
	return pkg.VaultAPIPage{Body: "# Progress\n- one\n"}, nil
}

// censusEmptyChildren is a ChildLister with no children.
type censusEmptyChildren struct{}

func (censusEmptyChildren) List(_ context.Context) ([]pkg.Session, error) {
	return nil, nil
}

var _ = ginkgo.Describe("censusFleetRows: the Go flagged-rows wiring", func() {
	ctx := context.Background()

	ginkgo.It("wires the parked signal and keeps only the classifier's eligible rows", func() {
		client := censusFakeVaultAPI{
			tasks: []pkg.VaultAPIRow{
				{
					ID: "t-good", Title: "Good Task", Path: "25 Tasks/Good Task.md",
					Status: "in_progress", Flag: true, Vault: "private-personal",
					SessionID: "sess-parked", Role: "agent", FlagSetBy: "operator",
				},
				{
					ID: "t-bad", Title: "Bad Task", Path: "25 Tasks/Bad Task.md",
					Status: "in_progress", Flag: true, Vault: "private-personal",
					Role: "agent", FlagSetBy: "operator",
				},
				{
					ID: "t-unflagged", Title: "Unflagged Task", Path: "25 Tasks/Unflagged Task.md",
					Status: "in_progress", Flag: false, Vault: "private-personal",
					Role: "agent", FlagSetBy: "operator",
				},
				{
					ID: "t-deferred", Title: "Deferred Task", Path: "25 Tasks/Deferred Task.md",
					Status: "in_progress", Flag: true, Vault: "private-personal",
					DeferDate: "2099-01-01", Role: "agent", FlagSetBy: "operator",
				},
			},
			pageErr: map[string]error{"t-bad": errors.New("vault-api 500")},
		}
		rows := censusFleetRows{
			Client:     client,
			Supervisor: censusEmptyChildren{},
			Registry:   pkg.NewSessionRegistry(ginkgo.GinkgoT().TempDir()),
			Now:        libtime.NewCurrentDateTime(),
			Waits: &censusWaitReader{read: func(declaredwait.Config) []string {
				return []string{"sess-parked"}
			}},
		}
		got, err := rows.Rows(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.HaveLen(1))
		gomega.Expect(got[0].Name).To(gomega.Equal("Good Task"))
		gomega.Expect(got[0].Branch).To(gomega.Equal("parked"))
		gomega.Expect(got[0].RowError).To(gomega.BeEmpty())
	})

	ginkgo.It("joins an in-flight wait read instead of starting another", func() {
		release := make(chan struct{})
		var calls atomic.Int32
		reader := &censusWaitReader{read: func(declaredwait.Config) []string {
			calls.Add(1)
			<-release
			return []string{"sess-parked"}
		}}
		done := make(chan map[string]bool, 1)
		go func() { done <- reader.wait(ctx) }()
		gomega.Eventually(func() int32 { return calls.Load() }).Should(gomega.Equal(int32(1)))

		// A caller whose context expires while the read is in flight gets the
		// last completed set (empty) and starts no second read.
		expired, cancel := context.WithCancel(ctx)
		cancel()
		gomega.Expect(reader.wait(expired)).To(gomega.BeEmpty())

		close(release)
		gomega.Expect(<-done).To(gomega.HaveKey("sess-parked"))
		gomega.Expect(calls.Load()).To(gomega.Equal(int32(1)))
	})

	ginkgo.It("returns the last completed set when the context expires", func() {
		release := make(chan struct{})
		var calls atomic.Int32
		reader := &censusWaitReader{read: func(declaredwait.Config) []string {
			if calls.Add(1) == 1 {
				return []string{"sess-first"}
			}
			<-release
			return []string{"sess-second"}
		}}
		gomega.Expect(reader.wait(ctx)).To(gomega.HaveKey("sess-first"))

		expired, cancel := context.WithCancel(ctx)
		cancel()
		gomega.Expect(reader.wait(expired)).To(gomega.HaveKey("sess-first"))

		close(release)
		gomega.Eventually(reader.current).Should(gomega.HaveKey("sess-second"))
	})

	ginkgo.It("wires the production tick through the vault-api source", func() {
		ginkgo.GinkgoT().Setenv("ATTENTION_STATE_DIR", ginkgo.GinkgoT().TempDir())
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/v1/tasks":
				if r.URL.Query().Get("running") == "true" {
					_, _ = w.Write([]byte(`{"items":[]}`))
					return
				}
				_, _ = w.Write([]byte(`{"items":[` +
					`{"id":"t-1","title":"Good Task","path":"25 Tasks/Good Task.md",` +
					`"status":"in_progress","flag":true,"vault":"private-personal",` +
					`"claude_session_id":"sess-1","role":"agent","flag_set_by":"operator"}]}`))
			case "/api/v1/tasks/t-1":
				_, _ = w.Write([]byte(`{"frontmatter":{},"body":"# Progress\n- one\n"}`))
			case "/api/v1/goals", "/api/v1/topics":
				_, _ = w.Write([]byte(`{"items":[]}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()
		oldURL := *flaggedTickVaultAPIURL
		*flaggedTickVaultAPIURL = server.URL + "/api/v1"
		defer func() { *flaggedTickVaultAPIURL = oldURL }()

		interval := time.Minute
		pushgateway := "http://127.0.0.1:1"
		flags := sessionCensusFlags{interval: &interval, pushgateway: &pushgateway}
		now := libtime.NewCurrentDateTime()
		tick := newSessionCensusTickWith(
			flags, now, censusEmptyChildren{},
			pkg.NewSessionRegistry(ginkgo.GinkgoT().TempDir()), nil, nil,
			sessionCensusDeps{},
		)
		gomega.Expect(tick).NotTo(gomega.BeNil())
		fleet, _, err := tick.Fleet.Read(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(fleet.Counts).To(gomega.HaveKey("task"))
		gomega.Expect(fleet.Counts["task"]["worker"]["absent"]).To(gomega.Equal(1))
	})
})

// censusForbiddenVaultAPI fails every read, so a spec proves the shared path
// never touched the vault client.
type censusForbiddenVaultAPI struct{}

func (censusForbiddenVaultAPI) List(_ context.Context, _ string) ([]pkg.VaultAPIRow, error) {
	return nil, errors.New("vault-api must not be called")
}

func (c censusForbiddenVaultAPI) ListAll(ctx context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	return c.List(ctx, kind)
}

func (c censusForbiddenVaultAPI) ListFields(
	ctx context.Context, kind string, _ []string,
) ([]pkg.VaultAPIRow, error) {
	return c.List(ctx, kind)
}

func (c censusForbiddenVaultAPI) ListRunning(_ context.Context, _ string) ([]pkg.VaultAPIRow, error) {
	return nil, errors.New("vault-api must not be called")
}

func (censusForbiddenVaultAPI) Page(_ context.Context, _, _, _ string) (pkg.VaultAPIPage, error) {
	return pkg.VaultAPIPage{}, errors.New("vault-api must not be called")
}

var _ = ginkgo.Describe("censusFleetRows: the shared flagged snapshot", func() {
	ctx := context.Background()

	ginkgo.It("serves the eligible rows from the shared snapshot and applies the declared wait", func() {
		shared := pkg.NewSharedIndexSnapshot()
		shared.Publish(map[string][]pkg.VaultAPIRow{
			"task": {{Title: "Good Task"}},
		}, []pkg.FlaggedRow{
			{Kind: "task", Name: "Good Task", SessionID: "sess-parked", Branch: "resume", Flag: true, Role: "worker"},
			{Kind: "task", Name: "Live Task", SessionID: "sess-live", Branch: "skip", Flag: true, Role: "worker"},
			{Kind: "task", Name: "Bad Task", RowError: "vault-api 500", Flag: true},
			{Kind: "task", Name: "Unflagged", Branch: "create", Flag: false},
			{Kind: "task", Name: "Deferred", SessionID: "sess-parked", Branch: "resume", Flag: true, Deferred: true},
		}, time.Now())
		rows := censusFleetRows{
			Client: censusForbiddenVaultAPI{},
			Shared: shared,
			Waits: &censusWaitReader{read: func(declaredwait.Config) []string {
				return []string{"sess-parked"}
			}},
		}
		got, err := rows.Rows(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.HaveLen(2))
		gomega.Expect(got[0].Name).To(gomega.Equal("Good Task"))
		gomega.Expect(got[0].Branch).To(gomega.Equal("parked"))
		gomega.Expect(got[1].Name).To(gomega.Equal("Live Task"))
		gomega.Expect(got[1].Branch).To(gomega.Equal("skip"))
	})

	ginkgo.It("falls back to the vault read when the shared snapshot is stale", func() {
		shared := pkg.NewSharedIndexSnapshot()
		shared.Publish(map[string][]pkg.VaultAPIRow{}, []pkg.FlaggedRow{
			{Kind: "task", Name: "Stale Task", Branch: "skip", Flag: true},
		}, time.Now().Add(-2*time.Hour))
		rows := censusFleetRows{
			Client: censusFakeVaultAPI{tasks: []pkg.VaultAPIRow{{
				ID: "t-1", Title: "Fresh Task", Path: "25 Tasks/Fresh Task.md",
				Status: "in_progress", Flag: true, Vault: "private-personal",
				Role: "agent", FlagSetBy: "operator",
			}}},
			Supervisor: censusEmptyChildren{},
			Registry:   pkg.NewSessionRegistry(ginkgo.GinkgoT().TempDir()),
			Now:        libtime.NewCurrentDateTime(),
			Shared:     shared,
			Waits: &censusWaitReader{read: func(declaredwait.Config) []string {
				return nil
			}},
		}
		got, err := rows.Rows(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.HaveLen(1))
		gomega.Expect(got[0].Name).To(gomega.Equal("Fresh Task"))
	})
})

var _ = ginkgo.Describe("censusWaitReader: the declared-wait set is reused for its ttl", func() {
	ctx := context.Background()

	ginkgo.It("reads once inside the ttl and again after it", func() {
		now := time.Date(2026, 12, 21, 21, 0, 0, 0, time.UTC)
		clock := libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime {
			return libtime.DateTime(now)
		})
		var calls atomic.Int32
		reader := &censusWaitReader{
			now: clock,
			ttl: 5 * time.Minute,
			read: func(declaredwait.Config) []string {
				calls.Add(1)
				return []string{"sess-parked"}
			},
		}
		gomega.Expect(reader.wait(ctx)).To(gomega.HaveKey("sess-parked"))
		gomega.Expect(calls.Load()).To(gomega.Equal(int32(1)))

		now = now.Add(4 * time.Minute)
		gomega.Expect(reader.wait(ctx)).To(gomega.HaveKey("sess-parked"))
		gomega.Expect(calls.Load()).To(gomega.Equal(int32(1)))

		now = now.Add(2 * time.Minute)
		gomega.Expect(reader.wait(ctx)).To(gomega.HaveKey("sess-parked"))
		gomega.Expect(calls.Load()).To(gomega.Equal(int32(2)))
	})
})
