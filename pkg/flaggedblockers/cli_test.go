// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedblockers_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/flaggedblockers"
)

type fakeIndex struct {
	pages map[string]map[string]any
	fm    map[string]map[string]any
}

func (f *fakeIndex) Get(vault, title string) map[string]any {
	return f.pages[vault+"\x00"+title]
}
func (f *fakeIndex) Frontmatter(page map[string]any) map[string]any {
	return f.fm[strings.Join([]string{asString(page["vault"]), asString(page["title"])}, "\x00")]
}
func asString(value any) string { text, _ := value.(string); return text }

var _ = Describe("flagged-blockers classify and act", func() {
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)

	It("classifies chains, cycles, claimed rows and every action", func() {
		index := &fakeIndex{pages: map[string]map[string]any{
			"v\x00B": {"vault": "v", "title": "B", "kind": "task", "status": "in_progress", "phase": "execution"},
			"v\x00F": {"vault": "v", "title": "F", "kind": "task", "status": "in_progress", "phase": "execution", "blocked_by": []any{"[[G]]"}},
			"v\x00G": {"vault": "v", "title": "G", "kind": "goal", "status": "next"},
			"v\x00I": {"vault": "v", "title": "I", "kind": "task", "status": "aborted"},
			"v\x00K": {"vault": "v", "title": "K", "kind": "task", "status": "hold"},
			"v\x00M": {"vault": "v", "title": "M", "kind": "task", "status": "in_progress", "phase": "execution", "claude_session_id": "s1"},
			"v\x00O": {"vault": "v", "title": "O", "kind": "task", "status": "in_progress", "phase": "execution", "blocked_by": []any{"[[P]]"}},
			"v\x00P": {"vault": "v", "title": "P", "kind": "task", "status": "in_progress", "phase": "execution", "blocked_by": []any{"[[O]]"}},
		}}
		census := map[string]any{"rows": []any{
			map[string]any{"vault": "v", "name": "A", "reason": "blocked", "waiting_on": map[string]any{"blockers": []any{"[[B]]"}}},
			map[string]any{"vault": "v", "name": "C", "reason": "blocked", "waiting_on": map[string]any{"blockers": []any{"[[D]]"}}},
			map[string]any{"vault": "v", "name": "E", "reason": "blocked", "waiting_on": map[string]any{"blockers": []any{"[[F]]"}}},
			map[string]any{"vault": "v", "name": "H", "reason": "blocked", "waiting_on": map[string]any{"blockers": []any{"[[I]]"}}},
			map[string]any{"vault": "v", "name": "J", "reason": "blocked", "waiting_on": map[string]any{"blockers": []any{"[[K]]"}}},
			map[string]any{"vault": "v", "name": "L", "reason": "blocked", "waiting_on": map[string]any{"blockers": []any{"[[M]]"}}},
			map[string]any{"vault": "v", "name": "N", "reason": "blocked", "waiting_on": map[string]any{"blockers": []any{"[[O]]"}}},
			map[string]any{"vault": "v", "name": "M", "reason": "not-absent"},
		}}
		plan := flaggedblockers.Classify(census, index, map[string]bool{"s1": true}, nil, now,
			&flaggedblockers.Slot{Count: intPtr(1), Target: 2})
		Expect(plan.BlockedRows).To(Equal(6))
		Expect(plan.RawBlockers).To(Equal(6))
		Expect(plan.EndBlockers).To(Equal(5))
		Expect(plan.Claimed).To(Equal(0))
		Expect(plan.Cycles).To(HaveLen(1))
		actions := map[string]string{}
		for _, b := range plan.Blockers {
			actions[b.Name] = b.Action
		}
		Expect(actions["B"]).To(Equal("open"))
		Expect(actions["D"]).To(Equal("check"))
		Expect(actions["G"]).To(Equal("goal"))
		Expect(actions["I"]).To(Equal("drop blocker"))
		Expect(actions["K"]).To(Equal("decide"))
	})

	It("dedupes rotated cycles by their member set", func() {
		index := &fakeIndex{pages: map[string]map[string]any{
			"v\x00O": {"vault": "v", "title": "O", "kind": "task", "status": "in_progress", "phase": "execution", "blocked_by": []any{"[[P]]"}},
			"v\x00P": {"vault": "v", "title": "P", "kind": "task", "status": "in_progress", "phase": "execution", "blocked_by": []any{"[[O]]"}},
		}}
		census := map[string]any{"rows": []any{
			map[string]any{"vault": "v", "name": "N", "reason": "blocked", "waiting_on": map[string]any{"blockers": []any{"[[O]]"}}},
			map[string]any{"vault": "v", "name": "Q", "reason": "blocked", "waiting_on": map[string]any{"blockers": []any{"[[P]]"}}},
		}}
		plan := flaggedblockers.Classify(census, index, nil, nil, now, nil)
		Expect(plan.Cycles).To(HaveLen(1))
	})

	It("acts on an answered row card and writes to-open.txt", func() {
		dir := GinkgoT().TempDir()
		plan := map[string]any{"row_card": true, "blockers": []any{map[string]any{
			"vault": "v", "name": "Alpha", "action": "approve", "status": "in_progress",
			"phase": "todo", "why": "w", "frees": []any{}, "frees_live": []any{}, "freed_managers": []any{},
		}}}
		rawPlan, _ := json.Marshal(plan)
		Expect(os.WriteFile(filepath.Join(dir, "c1.plan.json"), rawPlan, 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "c1.item"), []byte("item-1234\n"), 0o600)).To(Succeed())
		var out bytes.Buffer
		var commands [][]string
		deps := flaggedblockers.MainDeps{
			Stdout: &out,
			RunCommand: func(argv []string, timeout time.Duration) (string, int, error) {
				commands = append(commands, argv)
				if strings.Contains(strings.Join(argv, " "), "attention-ask") {
					return "ANSWERED: option: approve and open\nANSWERED_BY: operator\n", 0, nil
				}
				return "", 0, nil
			},
		}
		readRow := func(vault, name string) (map[string]any, error) {
			return map[string]any{"vault": "v", "title": "Alpha", "status": "in_progress", "phase": "todo"}, nil
		}
		done := flaggedblockers.Act(dir, "/fake/attention-ask.py", deps, readRow, func() map[string]bool {
			return map[string]bool{}
		})
		Expect(done).To(Equal(1))
		Expect(out.String()).To(ContainSubstring("approved 1, started 0, handed 1 row(s)"))
		Expect(commands).To(ContainElement(ContainElement("approve")))
		toOpen, err := os.ReadFile(filepath.Join(dir, "to-open.txt"))
		Expect(err).To(BeNil())
		Expect(string(toOpen)).To(Equal("v|Alpha\n"))
		acted, err := os.ReadFile(filepath.Join(dir, "c1.acted"))
		Expect(err).To(BeNil())
		Expect(strings.TrimSpace(string(acted))).To(Equal("confirmed"))
	})

	It("keeps the card for retry when the row cannot be re-read", func() {
		dir := GinkgoT().TempDir()
		plan := map[string]any{"row_card": true, "blockers": []any{map[string]any{
			"vault": "v", "name": "Alpha", "action": "approve", "status": "in_progress",
			"phase": "todo", "why": "w",
		}}}
		rawPlan, _ := json.Marshal(plan)
		Expect(os.WriteFile(filepath.Join(dir, "c3.plan.json"), rawPlan, 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "c3.item"), []byte("item-9999\n"), 0o600)).To(Succeed())
		var out bytes.Buffer
		deps := flaggedblockers.MainDeps{
			Stdout: &out,
			RunCommand: func(argv []string, timeout time.Duration) (string, int, error) {
				return "ANSWERED: option: approve and open\n", 0, nil
			},
		}
		done := flaggedblockers.Act(dir, "/fake/attention-ask.py", deps, func(string, string) (map[string]any, error) {
			return nil, errors.New("vault-api down")
		}, func() map[string]bool { return map[string]bool{} })
		Expect(done).To(Equal(0))
		Expect(out.String()).To(ContainSubstring("could not be re-read"))
		_, err := os.Stat(filepath.Join(dir, "c3.acted"))
		Expect(os.IsNotExist(err)).To(BeTrue(), "the card stays for retry")
	})

	It("drops an unmatched answer and keeps a stale row from acting", func() {
		dir := GinkgoT().TempDir()
		plan := map[string]any{"blockers": []any{map[string]any{
			"vault": "v", "name": "Alpha", "action": "approve", "status": "in_progress",
			"phase": "todo", "why": "w",
		}}}
		rawPlan, _ := json.Marshal(plan)
		Expect(os.WriteFile(filepath.Join(dir, "c2.plan.json"), rawPlan, 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "c2.item"), []byte("item-5678\n"), 0o600)).To(Succeed())
		var out bytes.Buffer
		deps := flaggedblockers.MainDeps{
			Stdout: &out,
			RunCommand: func(argv []string, timeout time.Duration) (string, int, error) {
				return "ANSWERED: something unrelated\n", 0, nil
			},
		}
		done := flaggedblockers.Act(dir, "/fake/attention-ask.py", deps, func(string, string) (map[string]any, error) {
			return map[string]any{"status": "in_progress", "phase": "todo"}, nil
		}, func() map[string]bool { return map[string]bool{} })
		Expect(done).To(Equal(1))
		_, err := os.Stat(filepath.Join(dir, "c2.item"))
		Expect(os.IsNotExist(err)).To(BeTrue(), "unmatched answer removes the stored card")
		Expect(out.String()).To(ContainSubstring("matched no row"))
	})
})
