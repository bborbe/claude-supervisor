// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedblockers_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/flaggedblockers"
)

var _ = Describe("flagged-blockers card drops rows already opened", func() {
	// now is the fixed clock the card reads: the taken-file window is measured against it.
	now := time.Date(2026, 12, 30, 1, 30, 0, 0, time.UTC)

	writePlan := func(dir string, names ...string) string {
		blockers := []any{}
		for _, name := range names {
			blockers = append(blockers, map[string]any{
				"vault": "v", "name": name, "action": "open",
				"why": "approved (phase execution) with no live session", "frees": []any{},
			})
		}
		raw, err := json.Marshal(map[string]any{"blockers": blockers})
		Expect(err).To(BeNil())
		path := filepath.Join(dir, "plan.json")
		Expect(os.WriteFile(path, raw, 0o600)).To(Succeed())
		return path
	}

	openNames := func(stdout string) []string {
		var routing struct {
			Open []struct {
				Name string `json:"name"`
			} `json:"open"`
		}
		Expect(json.Unmarshal([]byte(stdout), &routing)).To(Succeed())
		names := []string{}
		for _, row := range routing.Open {
			names = append(names, row.Name)
		}
		return names
	}

	card := func(args ...string) (string, int) {
		var out bytes.Buffer
		deps := flaggedblockers.MainDeps{Stdout: &out, Now: func() time.Time { return now }}
		code := flaggedblockers.Main(append([]string{"card"}, args...), deps)
		return out.String(), code
	}

	It("drops a row already queued and one opened in the previous round, and counts them", func() {
		dir := GinkgoT().TempDir()
		state := GinkgoT().TempDir()
		planPath := writePlan(dir, "Alpha", "Beta", "Gamma")
		Expect(os.WriteFile(filepath.Join(state, "to-open.txt"), []byte("v|Alpha\n"), 0o600)).To(Succeed())
		// Taken 25 minutes before now: the previous round's opens.
		Expect(os.WriteFile(filepath.Join(state, "to-open.txt.20261230T010500Z"), []byte("v|Beta\n"), 0o600)).To(Succeed())

		out, code := card("--plan", planPath, "--part", "routing", "--state-dir", state)
		Expect(code).To(Equal(0))
		Expect(openNames(out)).To(Equal([]string{"Gamma"}))

		out, code = card("--plan", planPath, "--part", "render", "--state-dir", state)
		Expect(code).To(Equal(0))
		Expect(out).To(ContainSubstring("0 operator card(s), 1 open request(s)"))
		Expect(out).To(ContainSubstring("already opened: 2 row(s) opened last round, not listed"))
	})

	It("lists a row again when its taken file is older than the round window", func() {
		dir := GinkgoT().TempDir()
		state := GinkgoT().TempDir()
		planPath := writePlan(dir, "Delta", "Beta")
		// The newest taken file is three hours old — history, not the previous round.
		Expect(os.WriteFile(filepath.Join(state, "to-open.txt.20261229T220000Z"), []byte("v|Delta\n"), 0o600)).To(Succeed())

		out, code := card("--plan", planPath, "--part", "routing", "--state-dir", state)
		Expect(code).To(Equal(0))
		Expect(openNames(out)).To(Equal([]string{"Delta", "Beta"}))

		out, code = card("--plan", planPath, "--part", "render", "--state-dir", state)
		Expect(code).To(Equal(0))
		Expect(out).NotTo(ContainSubstring("already opened:"))
	})

	It("keeps a row listed when its taken file is not the newest", func() {
		dir := GinkgoT().TempDir()
		state := GinkgoT().TempDir()
		planPath := writePlan(dir, "Delta", "Beta")
		Expect(os.WriteFile(filepath.Join(state, "to-open.txt.20261230T010000Z"), []byte("v|Delta\n"), 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(state, "to-open.txt.20261230T011500Z"), []byte("v|Beta\n"), 0o600)).To(Succeed())

		out, code := card("--plan", planPath, "--part", "routing", "--state-dir", state)
		Expect(code).To(Equal(0))
		Expect(openNames(out)).To(Equal([]string{"Delta"}))
	})

	It("lists every open row when no state dir is passed", func() {
		dir := GinkgoT().TempDir()
		state := GinkgoT().TempDir()
		planPath := writePlan(dir, "Alpha", "Beta")
		Expect(os.WriteFile(filepath.Join(state, "to-open.txt"), []byte("v|Alpha\n"), 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(state, "to-open.txt.20261230T010500Z"), []byte("v|Beta\n"), 0o600)).To(Succeed())

		out, code := card("--plan", planPath, "--part", "routing")
		Expect(code).To(Equal(0))
		Expect(openNames(out)).To(Equal([]string{"Alpha", "Beta"}))
	})

	It("drops a decide row already queued or opened last round, and counts it", func() {
		dir := GinkgoT().TempDir()
		state := GinkgoT().TempDir()
		raw, err := json.Marshal(map[string]any{"blockers": []any{
			map[string]any{"vault": "v", "name": "Alpha", "action": "decide", "status": "hold", "why": "status hold; nothing is running it", "frees": []any{}},
			map[string]any{"vault": "v", "name": "Beta", "action": "decide", "status": "next", "why": "status next; nothing is running it", "frees": []any{}},
		}})
		Expect(err).To(BeNil())
		planPath := filepath.Join(dir, "decide-plan.json")
		Expect(os.WriteFile(planPath, raw, 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(state, "to-open.txt"), []byte("v|Alpha\n"), 0o600)).To(Succeed())

		out, code := card("--plan", planPath, "--part", "routing", "--state-dir", state)
		Expect(code).To(Equal(0))
		Expect(out).To(ContainSubstring(`"name": "Beta"`))
		Expect(out).NotTo(ContainSubstring(`"name": "Alpha"`))

		out, code = card("--plan", planPath, "--part", "render", "--state-dir", state)
		Expect(code).To(Equal(0))
		Expect(out).To(ContainSubstring("0 operator card(s), 0 open request(s), 1 decide row(s)"))
		Expect(out).To(ContainSubstring("already opened: 1 row(s) opened last round, not listed"))
	})
})
