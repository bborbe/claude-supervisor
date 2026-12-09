// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package askedledger_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/askedledger"
)

func TestAskedLedger(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Asked Ledger Suite")
}

// fixedNow is the clock every spec runs on, so ages and stamps are deterministic.
var fixedNow = time.Date(2026, time.December, 8, 18, 0, 0, 0, time.UTC)

// newStore builds a store over a temp dir and a fixed clock, capturing output.
func newStore() (*askedledger.Store, *bytes.Buffer, *bytes.Buffer) {
	dir := ginkgo.GinkgoT().TempDir()
	out := &bytes.Buffer{}
	errOut := &bytes.Buffer{}
	return &askedledger.Store{
		Path:        filepath.Join(dir, "asked-ledger.json"),
		RegistryDir: filepath.Join(dir, "sessions"),
		Now:         func() time.Time { return fixedNow },
		Out:         out,
		Err:         errOut,
	}, out, errOut
}

// seed writes the ledger file with the given entries.
func seed(t ginkgo.GinkgoTInterface, path string, entries map[string]any) {
	payload := map[string]any{"version": 1, "entries": entries}
	encoded, err := json.Marshal(payload)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(path, encoded, 0o644)).To(gomega.Succeed())
}

var _ = ginkgo.Describe("claim", func() {
	ginkgo.It("claims a new subject", func() {
		store, out, _ := newStore()
		code := store.Run([]string{"claim", "--session", "s1", "--layer", "fleet", "--asker", "a1", "--text", "Q one"})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.Equal("claimed s1 (layer fleet)\n"))
	})

	ginkgo.It("reclaims when the same asker claims again", func() {
		store, out, _ := newStore()
		_ = store.Run([]string{"claim", "--session", "s1", "--layer", "fleet", "--asker", "a1", "--text", "Q one"})
		out.Reset()
		code := store.Run([]string{"claim", "--session", "s1", "--layer", "fleet", "--asker", "a1", "--text", "Q one v2"})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.Equal("reclaimed s1 (layer fleet)\n"))
	})

	ginkgo.It("holds when another asker already holds it", func() {
		store, out, _ := newStore()
		_ = store.Run([]string{"claim", "--session", "s1", "--layer", "fleet", "--asker", "a1", "--text", "Q one"})
		out.Reset()
		code := store.Run([]string{"claim", "--session", "s1", "--layer", "worker", "--asker", "a2", "--text", "Q two"})
		gomega.Expect(code).To(gomega.Equal(askedledger.HeldExit))
		gomega.Expect(out.String()).To(gomega.Equal("held by a1 (layer fleet) since 2026-12-08T18:00:00Z\n"))
	})

	ginkgo.It("reopens a resolved subject", func() {
		store, out, _ := newStore()
		_ = store.Run([]string{"claim", "--session", "s1", "--layer", "fleet", "--asker", "a1"})
		_ = store.Run([]string{"resolve", "--session", "s1", "--asker", "a1"})
		out.Reset()
		code := store.Run([]string{"claim", "--session", "s1", "--layer", "fleet", "--asker", "a2"})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.Equal("reopened s1 (layer fleet)\n"))
	})

	ginkgo.It("refuses a claim with both --session and --row", func() {
		store, _, _ := newStore()
		code := store.Run([]string{"claim", "--session", "s1", "--row", "r1", "--layer", "fleet"})
		gomega.Expect(code).To(gomega.Equal(2))
	})

	ginkgo.It("refuses an invalid layer", func() {
		store, _, _ := newStore()
		code := store.Run([]string{"claim", "--session", "s1", "--layer", "manager"})
		gomega.Expect(code).To(gomega.Equal(2))
	})

	ginkgo.It("refuses an empty subject", func() {
		store, _, _ := newStore()
		code := store.Run([]string{"claim", "--row", "   ", "--layer", "fleet", "--asker", "a1"})
		gomega.Expect(code).To(gomega.Equal(1))
	})
})

var _ = ginkgo.Describe("resolve", func() {
	ginkgo.It("resolves an open claim, then reports it already resolved", func() {
		store, out, _ := newStore()
		_ = store.Run([]string{"claim", "--session", "s1", "--layer", "fleet", "--asker", "a1"})
		out.Reset()
		gomega.Expect(store.Run([]string{"resolve", "--session", "s1", "--asker", "a1"})).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.Equal("resolved s1\n"))
		out.Reset()
		gomega.Expect(store.Run([]string{"resolve", "--session", "s1"})).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.Equal("already resolved s1\n"))
	})

	ginkgo.It("reports a missing entry", func() {
		store, out, _ := newStore()
		gomega.Expect(store.Run([]string{"resolve", "--session", "nope"})).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.Equal("no entry for nope\n"))
	})
})

var _ = ginkgo.Describe("list", func() {
	ginkgo.It("reports no open claims", func() {
		store, out, _ := newStore()
		gomega.Expect(store.Run([]string{"list"})).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.Equal("asked-ledger: no open claims\n"))
	})

	ginkgo.It("renders every open claim, sorted by layer then asked_at", func() {
		store, out, _ := newStore()
		_ = store.Run([]string{"claim", "--session", "s2", "--layer", "worker", "--asker", "a2", "--text", "W"})
		_ = store.Run([]string{"claim", "--session", "s1", "--layer", "fleet", "--asker", "a1", "--text", "F"})
		out.Reset()
		gomega.Expect(store.Run([]string{"list"})).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.Equal(
			"asked-ledger: 2 open claim(s), one consolidated list\n" +
				"  s1 · fleet · asked by a1 · 0m ago · F\n" +
				"  s2 · worker · asked by a2 · 0m ago · W\n"))
	})
})

var _ = ginkgo.Describe("prune", func() {
	oldEntry := func(state string) map[string]any {
		return map[string]any{
			"session": "s1", "asker": "a1", "layer": "fleet", "text": "Q",
			"asked_at": "2026-12-01T00:00:00Z", "state": state, "resolved_at": nil,
		}
	}

	ginkgo.It("drops an old entry with age alone when --no-liveness is given", func() {
		store, out, _ := newStore()
		seed(ginkgo.GinkgoT(), store.Path, map[string]any{"s1": oldEntry("open")})
		gomega.Expect(store.Run([]string{"prune", "--no-liveness"})).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.Equal("pruned 1 entry(ies), kept 0\n  - s1\n"))
	})

	ginkgo.It("keeps an old OPEN claim on a session the registry still holds", func() {
		store, out, _ := newStore()
		seed(ginkgo.GinkgoT(), store.Path, map[string]any{"s1": oldEntry("open")})
		gomega.Expect(os.MkdirAll(store.RegistryDir, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(store.RegistryDir, "1.json"),
			[]byte(`{"sessionId":"s1"}`), 0o644)).To(gomega.Succeed())
		gomega.Expect(store.Run([]string{"prune"})).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.Equal("pruned 0 entry(ies), kept 1\n"))
	})

	ginkgo.It("keeps a recent entry", func() {
		store, out, _ := newStore()
		recent := oldEntry("open")
		recent["asked_at"] = "2026-12-08T17:00:00Z"
		seed(ginkgo.GinkgoT(), store.Path, map[string]any{"s1": recent})
		gomega.Expect(store.Run([]string{"prune", "--no-liveness"})).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.Equal("pruned 0 entry(ies), kept 1\n"))
	})
})

var _ = ginkgo.Describe("usage", func() {
	ginkgo.It("exits 2 with no subcommand", func() {
		store, _, _ := newStore()
		gomega.Expect(store.Run(nil)).To(gomega.Equal(2))
	})

	ginkgo.It("exits 2 for an unknown subcommand", func() {
		store, _, _ := newStore()
		gomega.Expect(store.Run([]string{"bogus"})).To(gomega.Equal(2))
	})
})

var _ = ginkgo.Describe("row-keyed subjects", func() {
	ginkgo.It("claims a row key and normalises its whitespace", func() {
		store, out, _ := newStore()
		code := store.Run([]string{"claim", "--row", "  Some   Row ", "--layer", "fleet", "--asker", "a1"})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.Equal("claimed Some Row (layer fleet)\n"))
	})

	ginkgo.It("resolves a row key", func() {
		store, out, _ := newStore()
		_ = store.Run([]string{"claim", "--row", "R1", "--layer", "worker", "--asker", "a1"})
		out.Reset()
		gomega.Expect(store.Run([]string{"resolve", "--row", "R1", "--asker", "a1"})).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.Equal("resolved R1\n"))
	})
})

var _ = ginkgo.Describe("robustness", func() {
	ginkgo.It("reads a corrupt ledger as empty, not an error", func() {
		store, out, _ := newStore()
		gomega.Expect(os.WriteFile(store.Path, []byte("{not json"), 0o600)).To(gomega.Succeed())
		gomega.Expect(store.Run([]string{"list"})).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.Equal("asked-ledger: no open claims\n"))
	})

	ginkgo.It("records resolved_by when a different session resolves", func() {
		store, _, _ := newStore()
		_ = store.Run([]string{"claim", "--session", "s1", "--layer", "fleet", "--asker", "a1"})
		_ = store.Run([]string{"resolve", "--session", "s1", "--asker", "a2"})
		raw, err := os.ReadFile(store.Path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var data map[string]any
		gomega.Expect(json.Unmarshal(raw, &data)).To(gomega.Succeed())
		entry := data["entries"].(map[string]any)["s1"].(map[string]any)
		gomega.Expect(entry["state"]).To(gomega.Equal("resolved"))
		gomega.Expect(entry["resolved_by"]).To(gomega.Equal("a2"))
	})

	ginkgo.It("exits 1 when no asker can be resolved", func() {
		store, _, _ := newStore()
		previousCode := os.Getenv("CLAUDE_CODE_SESSION_ID")
		previousSession := os.Getenv("CLAUDE_SESSION_ID")
		_ = os.Setenv("CLAUDE_CODE_SESSION_ID", "")
		_ = os.Setenv("CLAUDE_SESSION_ID", "")
		defer func() {
			_ = os.Setenv("CLAUDE_CODE_SESSION_ID", previousCode)
			_ = os.Setenv("CLAUDE_SESSION_ID", previousSession)
		}()
		gomega.Expect(store.Run([]string{"claim", "--session", "s1", "--layer", "fleet"})).To(gomega.Equal(1))
	})
})
