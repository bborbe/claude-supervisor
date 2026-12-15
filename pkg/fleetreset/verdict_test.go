// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset_test

import (
	"errors"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetreset"
)

var _ = Describe("fleet-reset verdicts", func() {
	It("maps every exit code the instrument defines", func() {
		Expect(fleetreset.SessionVerdicts).To(Equal(map[int]fleetreset.Verdict{
			0: fleetreset.VerdictLive, 1: fleetreset.VerdictAbsent,
			2: fleetreset.VerdictUnknown, 3: fleetreset.VerdictAmbiguous,
			4: fleetreset.VerdictMalformed,
		}))
	})

	It("refuses ABSENT from an exit 1 that does not name it on stderr", func() {
		// ⚠️ The single most consequential rule in the file: exit 1 is BOTH the
		// instrument's ABSENT and Python's uncaught-exception code, and ABSENT is the one
		// verdict that authorises the destructive unlink.
		Expect(fleetreset.VerdictFrom(1, "")).To(Equal(fleetreset.VerdictUnknown))
		Expect(fleetreset.VerdictFrom(1, "Traceback (most recent call last)")).To(Equal(fleetreset.VerdictUnknown))
		Expect(fleetreset.VerdictFrom(1, "ABSENT")).To(Equal(fleetreset.VerdictAbsent))
	})

	It("passes the other codes through, and an unknown code as UNKNOWN", func() {
		Expect(fleetreset.VerdictFrom(0, "")).To(Equal(fleetreset.VerdictLive))
		Expect(fleetreset.VerdictFrom(2, "")).To(Equal(fleetreset.VerdictUnknown))
		Expect(fleetreset.VerdictFrom(3, "")).To(Equal(fleetreset.VerdictAmbiguous))
		Expect(fleetreset.VerdictFrom(4, "")).To(Equal(fleetreset.VerdictMalformed))
		Expect(fleetreset.VerdictFrom(9, "")).To(Equal(fleetreset.VerdictUnknown))
	})

	It("memoizes per id and answers UNKNOWN when the probe fails", func() {
		calls := 0
		deps := fleetreset.VerdictDeps{
			Probe: func(sid string) (string, string, int, error) {
				calls++
				return "LIVE", "", 0, nil
			},
			Memo: map[string]fleetreset.Verdict{},
		}
		Expect(fleetreset.SessionVerdict(deps, "s1")).To(Equal(fleetreset.VerdictLive))
		Expect(fleetreset.SessionVerdict(deps, "s1")).To(Equal(fleetreset.VerdictLive))
		Expect(calls).To(Equal(1), "one probe per id per run")

		failing := fleetreset.VerdictDeps{
			Probe: func(string) (string, string, int, error) {
				return "", "", 0, errors.New("probe failed")
			},
			Memo: map[string]fleetreset.Verdict{},
		}
		Expect(fleetreset.SessionVerdict(failing, "s2")).To(Equal(fleetreset.VerdictUnknown),
			"an unreadable probe is not a verdict about the session")
	})

	It("keeps the link for a pid that is not an integer", func() {
		// ⚠️ ps -p 1234.0 exits non-zero, which would read as dead and open the strip.
		deps := fleetreset.ProcDeps{
			Run:   func([]string) (string, int, error) { return "", 1, nil },
			Kill0: func(int) (bool, error) { return false, nil },
		}
		Expect(fleetreset.PidAliveGuarded(deps, 12.5)).To(BeTrue())
		Expect(fleetreset.PidAliveGuarded(deps, true)).To(BeTrue())
		Expect(fleetreset.PidAliveGuarded(deps, nil)).To(BeTrue())
		Expect(fleetreset.PidAliveGuarded(deps, "42")).To(BeTrue(), "a numeric string is not a pid")
		Expect(fleetreset.PidAliveGuarded(deps, float64(42))).To(BeFalse(), "an integer pid is judged")
	})
})

var _ = Describe("fleet-reset identity registry", func() {
	var dir string

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
	})

	It("answers nil for a MISSING directory, which is not the same as an empty one", func() {
		// ⚠️ Glob on a missing directory returns no paths rather than an error, so without
		// the IsDir guard an absent registry would read as "no session is live" — the one
		// reading that permits the destructive strip.
		Expect(fleetreset.IdentityRows(filepath.Join(dir, "missing"))).To(BeNil())
		Expect(fleetreset.IdentityRows(dir)).NotTo(BeNil(), "an existing empty dir is a real empty answer")
		Expect(fleetreset.IdentityRows(dir)).To(BeEmpty())
	})

	It("maps sessionId to pid and skips a record that is not an object", func() {
		Expect(os.WriteFile(filepath.Join(dir, "a.json"), []byte(`{"sessionId":"s1","pid":42}`), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "b.json"), []byte(`[]`), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "c.json"), []byte(`{"sessionId":"s3"}`), 0o644)).To(Succeed())
		rows := fleetreset.IdentityRows(dir)
		Expect(rows).To(HaveLen(1), "a list decodes to no map and is skipped")
		Expect(rows["s1"]).To(Equal(float64(42)))
	})

	It("answers ALIVE when the registry cannot be read, keeping the link", func() {
		deps := fleetreset.ProcDeps{
			Run:   func([]string) (string, int, error) { return "", 1, nil },
			Kill0: func(int) (bool, error) { return false, nil },
		}
		Expect(fleetreset.IdentityAlive(deps, "s1", filepath.Join(dir, "missing"))).To(BeTrue(),
			"keeping a link is always the safe move")
	})

	It("corroborates ABSENT against the registry's own pid", func() {
		Expect(os.WriteFile(filepath.Join(dir, "a.json"), []byte(`{"sessionId":"s1","pid":42}`), 0o644)).To(Succeed())
		alive := fleetreset.ProcDeps{
			Run: func(args []string) (string, int, error) {
				if args[1] == "stat=" {
					return "S+", 0, nil
				}
				return "", 1, nil
			},
			Kill0: func(int) (bool, error) { return true, nil },
		}
		Expect(fleetreset.IdentityAlive(alive, "s1", dir)).To(BeTrue(),
			"a running pid beats an ABSENT verdict — the endpoint's coverage gap")

		Expect(fleetreset.IdentityAlive(alive, "unknown-sid", dir)).To(BeFalse(),
			"no entry is no running pid")
	})
})

var _ = Describe("fleet-reset session ids and the snapshot", func() {
	It("collects the frontmatter id AND every indented metrics_sessions id", func() {
		// ⚠️ The metrics match is UNANCHORED on purpose: 64 of 124 tasks carrying a
		// metrics_sessions block carry no claude_session_id at all.
		fm := "\nclaude_session_id: primary-1\nmetrics_sessions:\n    - session_id: 'm1'\n    - session_id: m2\n    - session_id: m1\n"
		Expect(fleetreset.SessionIDsOf(fm)).To(Equal([]string{"primary-1", "m1", "m2"}),
			"deduped, primary first")
	})

	It("collects metrics ids when there is no primary id", func() {
		fm := "\nmetrics_sessions:\n    - session_id: m1\n"
		Expect(fleetreset.SessionIDsOf(fm)).To(Equal([]string{"m1"}))
	})

	It("evaluates the snapshot eagerly and fails closed for an unknown id", func() {
		calls := 0
		state := &fleetreset.LinkState{
			Verdict: func(sid string) fleetreset.Verdict { calls++; return fleetreset.VerdictAbsent },
			Alive:   func(sid string) bool { return false },
		}
		state.Snapshot([]string{"dead-1", "dead-2"})
		Expect(calls).To(Equal(2), "evaluated NOW, not lazily")
		Expect(state.Dead("dead-1")).To(BeTrue())
		Expect(state.Dead("never-seen")).To(BeFalse(), "fail closed")
	})

	It("does not call an id dead when the identity registry says it is alive", func() {
		// The 2026-11-10 case: ABSENT alone is not evidence of death.
		state := &fleetreset.LinkState{
			Verdict: func(string) fleetreset.Verdict { return fleetreset.VerdictAbsent },
			Alive:   func(string) bool { return true },
		}
		state.Snapshot([]string{"s1"})
		Expect(state.Dead("s1")).To(BeFalse())
	})
})
