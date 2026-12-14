// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("StalledTabEffect", func() {
	// ⚠️ `restart` and `carded` are BOTH `kept`: `restart` means the OPERATOR
	// answered and the real restart already ran, so claiming `restarted` would
	// attribute an act this leg never performed.
	ginkgo.It("maps every verdict onto the tick's closed effect set", func() {
		cases := []struct {
			verdict string
			token   string
			result  KeepaliveResult
			reason  string
		}{
			{"restart", "", KeepaliveResultKept, "handed-over"},
			{"carded", "", KeepaliveResultKept, "carded"},
			{"capped", "", KeepaliveResultCapped, ""},
			{"held", "", KeepaliveResultSkipped, "hold"},
			{"skipped", "busy-target", KeepaliveResultSkipped, "busy-target"},
			{"cannot-tell", "", KeepaliveResultSkipped, "cannot-tell"},
		}
		for _, c := range cases {
			effect := StalledTabEffect(StalledTab{SessionID: "s1", Verdict: c.verdict, Token: c.token})

			gomega.Expect(effect.Result).To(gomega.Equal(c.result), c.verdict)
			gomega.Expect(effect.Reason).To(gomega.Equal(c.reason), c.verdict)
			gomega.Expect(effect.SessionID).To(gomega.Equal("s1"))
		}
	})

	// A word this tick does not know is procedure/script drift, never a quiet fleet.
	ginkgo.It("treats an unknown verdict as undecidable, not as kept", func() {
		effect := StalledTabEffect(StalledTab{SessionID: "s1", Verdict: "invented"})

		gomega.Expect(effect.Result).To(gomega.Equal(KeepaliveResultSkipped))
		gomega.Expect(effect.Reason).To(gomega.Equal("cannot-tell"))
	})

	ginkgo.It("falls back to a bare reason when a skipped row carries no token", func() {
		effect := StalledTabEffect(StalledTab{Verdict: "skipped"})

		gomega.Expect(effect.Reason).To(gomega.Equal("skipped"))
	})
})

var _ = ginkgo.Describe("StalledTabsProcedure", func() {
	ctx := context.Background()

	ginkgo.It("names itself stalled-tabs", func() {
		gomega.Expect((&StalledTabsProcedure{}).Name()).To(gomega.Equal("stalled-tabs"))
	})

	ginkgo.It("reports none when no row is stalled", func() {
		procedure := &StalledTabsProcedure{Rows: func(context.Context) ([]StalledTab, error) { return nil, nil }}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect.Result).To(gomega.Equal(KeepaliveResultNone))
	})

	ginkgo.It("reports the first row, so the line names a session", func() {
		procedure := &StalledTabsProcedure{Rows: func(context.Context) ([]StalledTab, error) {
			return []StalledTab{
				{SessionID: "aaaaaaaa", Verdict: "held"},
				{SessionID: "bbbbbbbb", Verdict: "capped"},
			}, nil
		}}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect.SessionID).To(gomega.Equal("aaaaaaaa"))
		gomega.Expect(effect.Result).To(gomega.Equal(KeepaliveResultSkipped))
	})

	ginkgo.It("refuses a procedure wired without a row source", func() {
		_, err := (&StalledTabsProcedure{}).Run(ctx)

		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})

var _ = ginkgo.Describe("ParseStalledTabRows", func() {
	ctx := context.Background()

	ginkgo.It("reads the verdict from the first line and the reason from the second", func() {
		// ⚠️ The step prints `print("carded")` then its reason line — the plain
		// shape, captured from `scripts/stalled-tab-restart.py` before deletion.
		// A tab-separated fixture here would pin a format NOTHING produces, which
		// is how the original parser came to read every real row as zero.
		rows, err := ParseStalledTabRows(ctx, "carded\n")

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(rows).To(gomega.Equal([]StalledTab{{Verdict: "carded"}}))

		rows, _ = ParseStalledTabRows(ctx, "skipped\nnot-busy (the dry run would have restarted it)\n")
		gomega.Expect(rows).To(gomega.Equal([]StalledTab{{
			Verdict: "skipped",
			Token:   "not-busy (the dry run would have restarted it)",
		}}))
	})

	ginkgo.It("returns no row when the first line is not a verdict", func() {
		rows, _ := ParseStalledTabRows(ctx, "deadbeef\tnot-a-verdict\n")

		gomega.Expect(rows).To(gomega.BeEmpty())
	})
})

// ⚠️ The safety properties of this leg, asserted against its own wiring source.
// `--allow-busy-lapse` is the operator's own judgement (ruled 2026-11-12) and the
// tick must never carry it. `--dry-run` must not appear either: the Python script
// never accepted it, so the tick's old argument made argparse exit 2 on every
// stalled row and the leg reported `cannot-tell` for its whole population. The
// unattended dry run is the leg's own first step now, and the tick reaches it
// through `stalledtabs.NewRunner` rather than through a script path.
var _ = ginkgo.Describe("the stalled-tabs wiring", func() {
	ginkgo.It("never passes --allow-busy-lapse, and drives the in-process leg", func() {
		source, err := os.ReadFile(filepath.Join("..", "main_keepalive.go"))
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		// ⚠️ Comments are stripped first: this file's own comments NAME the
		// forbidden flag while explaining why it must never be passed, so a raw
		// scan fails on the documentation rather than on a call.
		text := codeOnly(string(source))

		gomega.Expect(strings.Contains(text, "--allow-busy-lapse")).To(
			gomega.BeFalse(),
			"the tick must never pass --allow-busy-lapse: that flag is the operator's own judgement",
		)
		gomega.Expect(strings.Contains(text, `"--dry-run"`)).To(
			gomega.BeFalse(),
			"the tick must not pass --dry-run: the script never accepted it, and the port's unattended path is a dry run by construction",
		)
		gomega.Expect(strings.Contains(text, "stalledtabs.NewRunner(")).To(
			gomega.BeTrue(),
			"the tick must drive the in-process leg, not exec a deleted script",
		)
	})
})

// codeOnly drops whole-line and trailing `//` comments so a source scan reads the
// code rather than the prose that describes it.
func codeOnly(source string) string {
	lines := strings.Split(source, "\n")
	for i, line := range lines {
		if idx := strings.Index(line, "//"); idx >= 0 {
			lines[i] = line[:idx]
		}
	}
	return strings.Join(lines, "\n")
}

// ⚠️ SC3a's flip for this port. The tick's own line must read `result=error`
// when the row source fails and must NOT read the steady-state `kept`. Without
// this assertion the criterion could only be satisfied by breaking the predicate,
// running `make install` and restarting the live daemon — this is the same shape
// that already closes `session-holds` (`pkg/keepalive_session_holds_test.go`).
var _ = ginkgo.Describe("stalled-tabs predicate flip", func() {
	ctx := context.Background()

	tickLine := func(rows func(context.Context) ([]StalledTab, error)) string {
		lines := []string{}
		job := &KeepaliveJob{
			Procedures: []KeepaliveProcedure{&StalledTabsProcedure{Rows: rows}},
			Logf:       func(line string) { lines = append(lines, line) },
		}
		job.TickAndLog(ctx)
		gomega.Expect(lines).To(gomega.HaveLen(1))
		return lines[0]
	}

	ginkgo.It("writes result=none when the row source returns nothing", func() {
		line := tickLine(func(context.Context) ([]StalledTab, error) { return nil, nil })

		gomega.Expect(line).To(gomega.Equal("job=keepalive action=stalled-tabs result=none"))
	})

	ginkgo.It("flips to result=error when the predicate is broken", func() {
		line := tickLine(func(context.Context) ([]StalledTab, error) { return nil, os.ErrInvalid })

		gomega.Expect(line).To(gomega.HavePrefix("job=keepalive action=stalled-tabs result=error"))
		gomega.Expect(line).NotTo(gomega.ContainSubstring("result=kept"))
	})
})
