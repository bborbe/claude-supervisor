// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

// fakeRegistry answers Live from a fixed slice, or with a fixed error.
type fakeRegistry struct {
	entries []pkg.RegistryEntry
	err     error
}

func (f fakeRegistry) Live(ctx context.Context) ([]pkg.RegistryEntry, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.entries, nil
}

// fakeIndex answers ListFields per kind, from rows or a per-kind error.
type fakeIndex struct {
	rows map[string][]pkg.VaultAPIRow
	errs map[string]error
	// requested, when non-nil, records the field list passed per kind.
	requested map[string][]string
}

func (f fakeIndex) ListFields(
	ctx context.Context,
	kind string,
	fields []string,
) ([]pkg.VaultAPIRow, error) {
	if f.requested != nil {
		f.requested[kind] = append([]string(nil), fields...)
	}
	if err := f.errs[kind]; err != nil {
		return nil, err
	}
	return f.rows[kind], nil
}

// newSource wires a Source over the given fakes and the real injected clock.
func newSource(registry LiveRegistry, index IndexReader) Source {
	return Source{Registry: registry, Index: index, Now: libtime.NewCurrentDateTime()}
}

// renderSnapshot runs one snapshot through CensusOf and Render.
func renderSnapshot(ctx context.Context, registry LiveRegistry, index IndexReader) string {
	snap, err := newSource(registry, index).Snapshot(ctx)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	text, err := Render(ctx, CensusOf(snap, nil))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return text
}

var _ = ginkgo.Describe("entrypoint: the registry entry decides the mode", func() {
	ctx := context.Background()

	ginkgo.It("renders interactive once, headless twice and invalid once", func() {
		registry := fakeRegistry{entries: []pkg.RegistryEntry{
			{SessionID: "a", Entrypoint: "cli"},
			{SessionID: "b", Entrypoint: "sdk-cli"},
			{SessionID: "c"},
			{SessionID: "d", Entrypoint: "tmux"},
		}}
		text := renderSnapshot(ctx, registry, fakeIndex{})
		gomega.Expect(text).To(gomega.ContainSubstring(
			`claude_sessions{kind="worker",mode="interactive",role="unknown",task_mode="unknown"} 1`))
		gomega.Expect(text).To(gomega.ContainSubstring(
			`claude_sessions{kind="worker",mode="headless",role="unknown",task_mode="unknown"} 2`))
		gomega.Expect(text).To(gomega.ContainSubstring(
			`claude_sessions{kind="worker",mode="invalid",role="unknown",task_mode="unknown"} 1`))
		gomega.Expect(text).To(gomega.ContainSubstring(
			`claude_session_census_defaulted_sessions{axis="mode"} 1`))
		gomega.Expect(text).To(gomega.ContainSubstring(
			`claude_session_census_invalid_sessions{reason="entrypoint"} 1`))
	})
})

var _ = ginkgo.Describe("manager-headless: a manager on an sdk-cli session is invalid", func() {
	ctx := context.Background()

	ginkgo.It("renders the manager as an invalid headless row", func() {
		registry := fakeRegistry{entries: []pkg.RegistryEntry{
			{SessionID: "m", Name: RootManagerName, Entrypoint: "sdk-cli"},
		}}
		text := renderSnapshot(ctx, registry, fakeIndex{})
		gomega.Expect(text).To(gomega.ContainSubstring(
			`claude_sessions{kind="invalid",mode="headless",role="manager",task_mode="unknown"} 1`))
		gomega.Expect(text).To(gomega.ContainSubstring(
			`claude_session_census_invalid_sessions{reason="manager_headless"} 1`))
	})

	ginkgo.It("renders the manager as a manager on a cli session", func() {
		registry := fakeRegistry{entries: []pkg.RegistryEntry{
			{SessionID: "m", Name: RootManagerName, Entrypoint: "cli"},
		}}
		text := renderSnapshot(ctx, registry, fakeIndex{})
		gomega.Expect(text).To(gomega.ContainSubstring(
			`claude_sessions{kind="manager",mode="interactive",role="manager",task_mode="unknown"} 1`))
		gomega.Expect(text).To(gomega.ContainSubstring(
			`claude_session_census_invalid_sessions{reason="manager_headless"} 0`))
	})
})

var _ = ginkgo.Describe("anchor: a page supplies role and task_mode", func() {
	ctx := context.Background()

	ginkgo.It("uses the first task row and lets a goal anchor name a manager", func() {
		registry := fakeRegistry{entries: []pkg.RegistryEntry{
			{SessionID: "task-sess", Entrypoint: "cli"},
			{SessionID: "goal-sess", Entrypoint: "cli"},
		}}
		index := fakeIndex{rows: map[string][]pkg.VaultAPIRow{
			"topic": {{Title: "Ops"}},
			"goal":  {{Title: "Ship It", SessionID: "goal-sess"}},
			"task": {
				{SessionID: "task-sess", Role: RoleAgent, Mode: "headless"},
				{SessionID: "task-sess", Role: RoleHuman},
			},
		}}
		text := renderSnapshot(ctx, registry, index)
		gomega.Expect(text).To(gomega.ContainSubstring(
			`claude_sessions{kind="worker",mode="interactive",role="agent",task_mode="headless"} 1`))
		gomega.Expect(text).To(gomega.ContainSubstring(
			`claude_sessions{kind="manager",mode="interactive",role="manager",task_mode="unknown"} 1`))
		gomega.Expect(text).NotTo(gomega.ContainSubstring(`role="human"`))
	})
})

var _ = ginkgo.Describe("snapshot: one kind failing degrades, never empties", func() {
	ctx := context.Background()

	ginkgo.It("keeps manager subjects when the task index fails", func() {
		registry := fakeRegistry{entries: []pkg.RegistryEntry{
			{SessionID: "m", Name: "Ship It Goal Manager", Entrypoint: "cli"},
		}}
		index := fakeIndex{
			rows: map[string][]pkg.VaultAPIRow{"goal": {{Title: "Ship It"}}},
			errs: map[string]error{"task": errors.New(ctx, "boom")},
		}
		snap, err := newSource(registry, index).Snapshot(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(snap.Notes).To(gomega.HaveLen(1))
		gomega.Expect(snap.Notes[0]).To(gomega.ContainSubstring("task"))
		gomega.Expect(snap.Subjects).To(gomega.HaveKey("ship it"))
	})

	ginkgo.It("classifies every session as defaulted when all kinds fail", func() {
		registry := fakeRegistry{entries: []pkg.RegistryEntry{
			{SessionID: "a"},
			{SessionID: "b"},
		}}
		index := fakeIndex{errs: map[string]error{
			"topic": errors.New(ctx, "topic down"),
			"goal":  errors.New(ctx, "goal down"),
			"task":  errors.New(ctx, "task down"),
		}}
		snap, err := newSource(registry, index).Snapshot(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		census := CensusOf(snap, nil)
		for _, session := range census.Sessions {
			gomega.Expect(session.DefaultedKind).To(gomega.BeTrue())
		}
		text, err := Render(ctx, census)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(text).To(gomega.ContainSubstring("claude_sessions_total 2"))
	})
})

var _ = ginkgo.Describe("registry: an unreadable registry is an error", func() {
	ctx := context.Background()

	ginkgo.It("returns the error and never builds a census", func() {
		registry := fakeRegistry{err: errors.New(ctx, "unreadable")}
		snap, err := newSource(registry, fakeIndex{}).Snapshot(ctx)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("live session registry"))
		gomega.Expect(snap.Sessions).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("snapshot-facts: the status split and the anchor's page facts", func() {
	ctx := context.Background()

	ginkgo.It("carries the registry status split on the snapshot", func() {
		registry := fakeRegistry{entries: []pkg.RegistryEntry{
			{SessionID: "a", Status: "busy"},
			{SessionID: "b", Status: "idle"},
			{SessionID: "c"},
		}}
		snap, err := newSource(registry, fakeIndex{}).Snapshot(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(snap.Statuses).To(gomega.Equal(map[string]int{
			"busy":    1,
			"idle":    1,
			"unknown": 1,
		}))
	})

	ginkgo.It("carries the anchor's title, status and defer date on the snapshot", func() {
		registry := fakeRegistry{entries: []pkg.RegistryEntry{
			{SessionID: "sess-1", Entrypoint: "cli"},
		}}
		index := fakeIndex{rows: map[string][]pkg.VaultAPIRow{
			"task": {{
				SessionID: "sess-1",
				Title:     "Placeholder Goal Five",
				Role:      RoleAgent,
				Mode:      "interactive",
				Status:    "hold",
				DeferDate: "2026-12-17",
			}},
		}}
		snap, err := newSource(registry, index).Snapshot(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(snap.Anchors).To(gomega.HaveKey("sess-1"))
		anchor := snap.Anchors["sess-1"]
		gomega.Expect(anchor.PageType).To(gomega.Equal("task"))
		gomega.Expect(anchor.Role).To(gomega.Equal(RoleAgent))
		gomega.Expect(anchor.Mode).To(gomega.Equal("interactive"))
		gomega.Expect(anchor.Title).To(gomega.Equal("Placeholder Goal Five"))
		gomega.Expect(anchor.Status).To(gomega.Equal("hold"))
		gomega.Expect(anchor.DeferDate).To(gomega.Equal("2026-12-17"))
	})
})

var _ = ginkgo.Describe("registry: the on-disk entrypoint key is read", func() {
	ctx := context.Background()

	ginkgo.It("reads entrypoint from the JSON key", func() {
		dir := ginkgo.GinkgoT().TempDir()
		body := `{"pid": ` + strconv.Itoa(os.Getpid()) +
			`, "sessionId": "sess-1", "status": "idle", "cwd": "/tmp",` +
			` "name": "tab", "entrypoint": "sdk-cli"}`
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, "123.json"), []byte(body), 0o600,
		)).To(gomega.Succeed())

		registry := pkg.NewSessionRegistry(dir)
		entries, err := registry.Entries(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(entries).To(gomega.HaveLen(1))
		gomega.Expect(entries[0].Entrypoint).To(gomega.Equal("sdk-cli"))

		live, err := registry.Live(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(live).To(gomega.HaveLen(1))
		gomega.Expect(live[0].Entrypoint).To(gomega.Equal("sdk-cli"))
	})
})

var _ = ginkgo.Describe("index projection: the census requests the fields its anchors read", func() {
	ctx := context.Background()

	ginkgo.It("asks for every anchor field for every kind", func() {
		requested := map[string][]string{}
		index := fakeIndex{requested: requested}
		_, err := newSource(fakeRegistry{}, index).Snapshot(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		for _, kind := range []string{"topic", "goal", "task"} {
			gomega.Expect(requested[kind]).To(gomega.ContainElements(
				"claude_session_id", "role", "mode", "title", "status", "defer_date",
			))
		}
	})
})

// countingIndex counts the ListFields calls a Source makes.
type countingIndex struct {
	inner fakeIndex
	calls int
}

func (c *countingIndex) ListFields(
	ctx context.Context,
	kind string,
	fields []string,
) ([]pkg.VaultAPIRow, error) {
	c.calls++
	return c.inner.ListFields(ctx, kind, fields)
}

var _ = ginkgo.Describe("shared index snapshot: the census reuses the flagged tick's read", func() {
	ctx := context.Background()

	ginkgo.It("resolves anchors from a fresh shared snapshot without listing the index", func() {
		shared := pkg.NewSharedIndexSnapshot()
		shared.Publish(map[string][]pkg.IndexRow{
			"task": {{
				Title: "Shared Task", Status: "in_progress", SessionID: "sess-1",
				Role: "agent", Mode: "interactive", DeferDate: "",
			}},
		}, nil, time.Now())
		index := &countingIndex{}
		source := Source{
			Registry: fakeRegistry{entries: []pkg.RegistryEntry{{SessionID: "sess-1"}}},
			Index:    index,
			Shared:   shared,
			Now:      libtime.NewCurrentDateTime(),
		}
		snap, err := source.Snapshot(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(index.calls).To(gomega.Equal(0))
		gomega.Expect(snap.Anchors).To(gomega.HaveKey("sess-1"))
		gomega.Expect(snap.Anchors["sess-1"].Title).To(gomega.Equal("Shared Task"))
	})

	ginkgo.It("falls back to a direct read when the shared snapshot is stale", func() {
		shared := pkg.NewSharedIndexSnapshot()
		shared.Publish(map[string][]pkg.IndexRow{
			"task": {{Title: "Stale Task", SessionID: "sess-1"}},
		}, nil, time.Now().Add(-2*time.Hour))
		index := &countingIndex{inner: fakeIndex{rows: map[string][]pkg.VaultAPIRow{
			"task": {{Title: "Fresh Task", SessionID: "sess-1"}},
		}}}
		source := Source{
			Registry: fakeRegistry{entries: []pkg.RegistryEntry{{SessionID: "sess-1"}}},
			Index:    index,
			Shared:   shared,
			Now:      libtime.NewCurrentDateTime(),
		}
		snap, err := source.Snapshot(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(index.calls).To(gomega.Equal(3))
		gomega.Expect(snap.Anchors["sess-1"].Title).To(gomega.Equal("Fresh Task"))
	})

	ginkgo.It("falls back to a direct read when no shared snapshot is wired", func() {
		index := &countingIndex{inner: fakeIndex{rows: map[string][]pkg.VaultAPIRow{
			"task": {{Title: "Fresh Task", SessionID: "sess-1"}},
		}}}
		source := Source{
			Registry: fakeRegistry{entries: []pkg.RegistryEntry{{SessionID: "sess-1"}}},
			Index:    index,
			Now:      libtime.NewCurrentDateTime(),
		}
		_, err := source.Snapshot(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(index.calls).To(gomega.Equal(3))
	})
})

// compactIndex answers ListIndexFieldsAt and records the calls; ListFields
// fails loudly so a spec proves the census takes the compact path when the
// client has one.
type compactIndex struct {
	rows  map[string][]pkg.IndexRow
	calls int
}

func (c *compactIndex) ListFields(
	ctx context.Context, kind string, fields []string,
) ([]pkg.VaultAPIRow, error) {
	return nil, errors.New(ctx, "full-row read must not be called when the compact reader exists")
}

func (c *compactIndex) ListIndexFieldsAt(
	_ context.Context, kind string, _ []string,
) ([]pkg.IndexRow, time.Time, error) {
	c.calls++
	return c.rows[kind], time.Now(), nil
}

var _ = ginkgo.Describe("compact index: the census reads IndexRow when the client has it", func() {
	ctx := context.Background()

	ginkgo.It("resolves anchors through the compact reader and never the full-row list", func() {
		index := &compactIndex{rows: map[string][]pkg.IndexRow{
			"task": {{Title: "Compact Task", Status: "in_progress", SessionID: "sess-1", Role: "agent", Mode: "headless"}},
		}}
		source := Source{
			Registry: fakeRegistry{entries: []pkg.RegistryEntry{{SessionID: "sess-1", Entrypoint: "cli"}}},
			Index:    index,
			Now:      libtime.NewCurrentDateTime(),
		}
		snap, err := source.Snapshot(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(index.calls).To(gomega.Equal(3))
		gomega.Expect(snap.Anchors).To(gomega.HaveKey("sess-1"))
		gomega.Expect(snap.Anchors["sess-1"].Title).To(gomega.Equal("Compact Task"))
	})
})
