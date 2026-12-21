// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/sessionholds"
)

var _ = ginkgo.Describe("session-holds auto-release wiring", func() {
	ctx := context.Background()

	const (
		completedSID = "aaaaaaaa-1111-2222-3333-444444444444"
		openSID      = "bbbbbbbb-1111-2222-3333-444444444444"
		goneSID      = "cccccccc-1111-2222-3333-444444444444"
	)

	depsFor := func(dir string) sessionholds.Deps {
		return sessionholds.Deps{
			StorePath:   filepath.Join(dir, "session-holds.json"),
			LockPath:    filepath.Join(dir, "session-holds.json.lock"),
			RoleMapPath: filepath.Join(dir, "role-map.json"),
			RegistryDir: filepath.Join(dir, "sessions"),
			Now:         func() time.Time { return time.Date(2026, 12, 20, 23, 0, 0, 0, time.UTC) },
			Environ:     func(string) string { return "" },
		}
	}

	writeHolds := func(deps sessionholds.Deps, sids ...string) {
		holds := map[string]any{}
		for _, sid := range sids {
			holds[sid] = map[string]any{
				"reason": "operator hand-resume", "held_at": "2026-12-20T21:00:00Z", "held_by": "operator",
			}
		}
		document := map[string]any{"version": 1, "holds": holds}
		raw, err := json.MarshalIndent(document, "", "  ")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(deps.StorePath, append(raw, '\n'), 0o600)).To(gomega.Succeed())
	}

	writeLive := func(deps sessionholds.Deps, sids ...string) {
		gomega.Expect(os.MkdirAll(deps.RegistryDir, 0o750)).To(gomega.Succeed())
		for _, sid := range sids {
			body := `{"sessionId": "` + sid + `", "name": "claude-` + sid[:1] + `"}`
			path := filepath.Join(deps.RegistryDir, sid+".json")
			gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
		}
	}

	holdKeys := func(deps sessionholds.Deps) []string {
		raw, err := os.ReadFile(deps.StorePath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var document struct {
			Holds map[string]any `json:"holds"`
		}
		gomega.Expect(json.Unmarshal(raw, &document)).To(gomega.Succeed())
		keys := make([]string, 0, len(document.Holds))
		for sid := range document.Holds {
			keys = append(keys, sid)
		}
		return keys
	}

	ginkgo.It("releases terminal-task and gone-session holds while keeping the open task", func() {
		dir := ginkgo.GinkgoT().TempDir()
		deps := depsFor(dir)
		writeHolds(deps, completedSID, openSID, goneSID)
		writeLive(deps, completedSID, openSID)
		rows := &fakeKeepaliveRows{rows: []pkg.VaultAPIRow{
			{Title: "Finished", SessionID: completedSID, Status: "completed"},
			{Title: "Open", SessionID: openSID, Status: "in_progress"},
		}}
		cache := newKeepaliveRowCache(rows)
		logs := []string{}
		sweep := newSessionHoldAutoRelease(
			[]pkg.Vault{{Name: "private-personal"}}, cache, deps,
			func(line string) { logs = append(logs, line) },
		)

		released, err := sweep(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(released).To(gomega.Equal([]sessionholds.Released{
			{SessionID: completedSID, Reason: "auto-release: task completed"},
			{SessionID: goneSID, Reason: "auto-release: session gone from registry"},
		}))
		gomega.Expect(holdKeys(deps)).To(gomega.Equal([]string{openSID}))
	})

	ginkgo.It("logs and keeps every hold when vault-api is unavailable", func() {
		dir := ginkgo.GinkgoT().TempDir()
		deps := depsFor(dir)
		writeHolds(deps, completedSID, goneSID)
		writeLive(deps, completedSID)
		cache := newKeepaliveRowCache(&fakeKeepaliveRows{err: errors.New("vault-api down")})
		logs := []string{}
		sweep := newSessionHoldAutoRelease(
			[]pkg.Vault{{Name: "private-personal"}}, cache, deps,
			func(line string) { logs = append(logs, line) },
		)

		released, err := sweep(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(released).To(gomega.BeEmpty())
		gomega.Expect(holdKeys(deps)).To(gomega.ConsistOf(completedSID, goneSID))
		gomega.Expect(strings.Join(logs, "\n")).To(gomega.ContainSubstring("vault-api unavailable"))
	})

	ginkgo.It("keeps unknown-session holds when the registry cannot be read", func() {
		dir := ginkgo.GinkgoT().TempDir()
		deps := depsFor(dir)
		writeHolds(deps, completedSID, goneSID)
		// No registry directory: LiveSessions fails closed.
		rows := &fakeKeepaliveRows{rows: []pkg.VaultAPIRow{
			{Title: "Finished", SessionID: completedSID, Status: "completed"},
		}}
		cache := newKeepaliveRowCache(rows)
		logs := []string{}
		sweep := newSessionHoldAutoRelease(
			[]pkg.Vault{{Name: "private-personal"}}, cache, deps,
			func(line string) { logs = append(logs, line) },
		)

		released, err := sweep(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(released).To(gomega.Equal([]sessionholds.Released{
			{SessionID: completedSID, Reason: "auto-release: task completed"},
		}))
		gomega.Expect(holdKeys(deps)).To(gomega.Equal([]string{goneSID}))
		gomega.Expect(strings.Join(logs, "\n")).To(gomega.ContainSubstring("registry read failed"))
	})
})
