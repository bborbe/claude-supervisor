// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset_test

import (
	"errors"
	"os"
	"regexp"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetreset"
)

var _ = Describe("fleet-reset stop path", func() {
	var killed []int
	var unlinked []string

	// harness builds deps over a fixed registry and records every signal and unlink.
	harness := func(entries []fleetreset.RegistryEntry, self int, parent int,
		alive map[int]bool, comm map[int]string, waitGone bool, dryRun bool) fleetreset.StopDeps {
		killed = nil
		unlinked = nil
		return fleetreset.StopDeps{
			Proc: fleetreset.ProcDeps{
				Self: self, Parent: parent,
				Run: func(args []string) (string, int, error) {
					return "", 1, errors.New("ps unavailable")
				},
				Kill0: func(pid int) (bool, error) { return alive[pid], nil },
			},
			Registry:      entries,
			SelfSessionID: "self-sid",
			Pattern:       regexp.MustCompile("claude"),
			Grace:         5,
			DryRun:        dryRun,
			Unlink:        func(path string) error { unlinked = append(unlinked, path); return nil },
			Kill: func(pid, signal int) error {
				killed = append(killed, pid)
				return nil
			},
			WaitGone: func(pid int, grace float64) bool { return waitGone },
		}
	}

	// PidAlive also consults `ps stat`, which the harness makes fail — an unreadable state
	// answers alive, which is what these cases assume.
	entry := func(path, sid string, pid any) fleetreset.RegistryEntry {
		record := map[string]any{"sessionId": sid, "name": "n"}
		if pid != nil {
			record["pid"] = pid
		}
		return fleetreset.RegistryEntry{Path: path, Record: record}
	}

	It("NEVER signals this process or an ancestor", func() {
		// ⚠️ The assertion that matters most: it cannot be made against a live process
		// without signalling one, which is why the whole path is seamed.
		deps := harness([]fleetreset.RegistryEntry{
			entry("/r/self.json", "self-sid", 100),
			entry("/r/ancestor.json", "other", 50),
		}, 100, 50, map[int]bool{100: true, 50: true}, nil, true, false)
		_, survivors, kept := fleetreset.StopSessions(deps)
		Expect(killed).To(BeEmpty(), "no signal may reach this process or an ancestor")
		Expect(survivors).To(BeEmpty())
		Expect(kept).To(Equal(2))
		Expect(unlinked).To(BeEmpty(), "a kept entry is not removed")
	})

	It("clears a stale entry with no integer pid without signalling", func() {
		deps := harness([]fleetreset.RegistryEntry{
			entry("/r/nopid.json", "s1", nil),
			entry("/r/boolpid.json", "s2", true),
			entry("/r/strpid.json", "s3", "42"),
		}, 100, 50, map[int]bool{}, nil, true, false)
		_, _, _ = fleetreset.StopSessions(deps)
		Expect(killed).To(BeEmpty(), "a boolean or numeric string is not a pid")
		Expect(unlinked).To(HaveLen(3), "stale metadata is cleared")
	})

	It("refuses a pid whose comm does not match the pattern and KEEPS its entry", func() {
		deps := harness([]fleetreset.RegistryEntry{entry("/r/other.json", "s1", 42)},
			100, 50, map[int]bool{42: true}, map[int]string{42: "python3"}, true, false)
		deps.Proc.Run = func(args []string) (string, int, error) {
			if args[1] == "comm=" {
				return "python3", 0, nil
			}
			return "S+", 0, nil
		}
		_, survivors, kept := fleetreset.StopSessions(deps)
		Expect(killed).To(BeEmpty())
		Expect(survivors).To(HaveLen(1))
		Expect(kept).To(Equal(1))
		Expect(unlinked).To(BeEmpty())
	})

	It("stops a matching pid and removes its entry only after it is proven gone", func() {
		deps := harness([]fleetreset.RegistryEntry{entry("/r/ok.json", "s1", 42)},
			100, 50, map[int]bool{42: true}, nil, true, false)
		deps.Proc.Run = func(args []string) (string, int, error) {
			if args[1] == "comm=" {
				return "claude", 0, nil
			}
			return "S+", 0, nil
		}
		_, survivors, _ := fleetreset.StopSessions(deps)
		Expect(killed).To(Equal([]int{42}))
		Expect(survivors).To(BeEmpty())
		Expect(unlinked).To(Equal([]string{"/r/ok.json"}))
	})

	It("keeps the entry and reports a survivor when the pid does not leave", func() {
		deps := harness([]fleetreset.RegistryEntry{entry("/r/stuck.json", "s1", 42)},
			100, 50, map[int]bool{42: true}, nil, false, false)
		deps.Proc.Run = func(args []string) (string, int, error) {
			if args[1] == "comm=" {
				return "claude", 0, nil
			}
			return "S+", 0, nil
		}
		_, survivors, kept := fleetreset.StopSessions(deps)
		Expect(killed).To(Equal([]int{42, 42}), "SIGTERM then SIGKILL after the grace window")
		Expect(survivors).To(HaveLen(1))
		Expect(kept).To(Equal(1))
		Expect(unlinked).To(BeEmpty(), "ordering: the entry goes only after the pid is gone")
	})

	It("signals nothing in a dry run and reports what it WOULD leave", func() {
		deps := harness([]fleetreset.RegistryEntry{entry("/r/ok.json", "s1", 42)},
			100, 50, map[int]bool{42: true}, nil, true, true)
		deps.Proc.Run = func(args []string) (string, int, error) {
			if args[1] == "comm=" {
				return "claude", 0, nil
			}
			return "S+", 0, nil
		}
		lines, survivors, kept := fleetreset.StopSessions(deps)
		Expect(killed).To(BeEmpty())
		Expect(unlinked).To(BeEmpty())
		Expect(survivors).To(BeEmpty())
		Expect(kept).To(Equal(0), "a dry run would stop it, so it leaves nothing for this row")
		Expect(lines[len(lines)-1]).To(ContainSubstring("would stop"))
	})

	It("reports a survivor and non-zero state when the registry entry cannot be removed", func() {
		deps := harness([]fleetreset.RegistryEntry{entry("/r/ok.json", "s1", 42)},
			100, 50, map[int]bool{42: true}, nil, true, false)
		deps.Proc.Run = func(args []string) (string, int, error) {
			if args[1] == "comm=" {
				return "claude", 0, nil
			}
			return "S+", 0, nil
		}
		deps.Unlink = func(string) error { return errors.New("read-only dir") }
		lines, survivors, kept := fleetreset.StopSessions(deps)
		Expect(survivors).To(HaveLen(1))
		Expect(kept).To(Equal(1))
		Expect(lines[len(lines)-1]).To(ContainSubstring("could not remove registry entry"))
	})

	It("tolerates an already-absent registry entry on unlink", func() {
		deps := harness([]fleetreset.RegistryEntry{entry("/r/ok.json", "s1", 42)},
			100, 50, map[int]bool{42: true}, nil, true, false)
		deps.Proc.Run = func(args []string) (string, int, error) {
			if args[1] == "comm=" {
				return "claude", 0, nil
			}
			return "S+", 0, nil
		}
		deps.Unlink = func(string) error { return os.ErrNotExist }
		_, survivors, kept := fleetreset.StopSessions(deps)
		Expect(survivors).To(BeEmpty(), "ENOENT is the desired end state")
		Expect(kept).To(Equal(0))
	})

	It("refuses with a nil pattern instead of panicking", func() {
		deps := harness([]fleetreset.RegistryEntry{entry("/r/ok.json", "s1", 42)},
			100, 50, map[int]bool{42: true}, nil, true, false)
		deps.Pattern = nil
		deps.Proc.Run = func(args []string) (string, int, error) {
			if args[1] == "comm=" {
				return "claude", 0, nil
			}
			return "S+", 0, nil
		}
		_, survivors, kept := fleetreset.StopSessions(deps)
		Expect(survivors).To(HaveLen(1))
		Expect(kept).To(Equal(1))
	})
})
