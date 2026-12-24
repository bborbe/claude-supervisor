// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package parknudge_test

import (
	"context"
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/parknudge"
)

func intPtr(v int) *int       { return &v }
func strPtr(v string) *string { return &v }

// row builds a candidate row with an open episode.
func row(sid, bucket string, minutes int) parknudge.Row {
	return parknudge.Row{
		Bucket:        bucket,
		SID:           sid,
		Name:          "Worker " + sid,
		Status:        "idle",
		WatchingMin:   intPtr(minutes),
		WatchingSince: strPtr("2026-12-12T10:00:00+01:00"),
	}
}

// baseOpts is the 900 s threshold with both gates off.
func baseOpts() parknudge.Options {
	return parknudge.Options{LimitSeconds: 900, ExitCommand: "claude-wrapper self-exit", ParkEventPath: "/x/park-event.py"}
}

// alwaysAnchored resolves every sid to a task name.
func alwaysAnchored(task string) parknudge.AnchorFunc {
	return func(ctx context.Context, sid string) (*string, error) { return strPtr(task), nil }
}

var _ = Describe("Evaluate", func() {
	var ctx context.Context

	BeforeEach(func() { ctx = context.Background() })

	It("treats 15 min as inside the allowance and 16 min as over it", func() {
		nudges, _, stats, err := parknudge.Evaluate(ctx,
			[]parknudge.Row{row("a", "watching", 15), row("b", "watching", 16)},
			parknudge.Ledger{}, baseOpts())
		Expect(err).NotTo(HaveOccurred())
		Expect(stats.Within).To(Equal(1))
		Expect(stats.Over).To(Equal(1))
		Expect(nudges).To(HaveLen(1))
		Expect(nudges[0].SID).To(Equal("b"))
	})

	It("counts a watching row but skips a working row however long it waited", func() {
		nudges, _, stats, err := parknudge.Evaluate(ctx,
			[]parknudge.Row{row("a", "watching", 40), row("b", "working", 40)},
			parknudge.Ledger{}, baseOpts())
		Expect(err).NotTo(HaveOccurred())
		Expect(stats.Watching).To(Equal(1))
		Expect(nudges).To(HaveLen(1))
		Expect(nudges[0].SID).To(Equal("a"))
	})

	It("admits an idle row only when the registry status reads idle", func() {
		busy := row("busy", "idle", 40)
		busy.Status = "busy"
		nudges, _, stats, err := parknudge.Evaluate(ctx,
			[]parknudge.Row{busy, row("idle", "idle", 40)},
			parknudge.Ledger{}, baseOpts())
		Expect(err).NotTo(HaveOccurred())
		Expect(stats.StatusSkipped).To(Equal(1))
		Expect(nudges).To(HaveLen(1))
		Expect(nudges[0].SID).To(Equal("idle"))
	})

	It("carries the ledger entry of a status-skipped row so it is not re-nudged later", func() {
		busy := row("busy", "idle", 40)
		busy.Status = "busy"
		prev := parknudge.Ledger{"busy": {Nudged: true, LastQuiet: 20, Episode: strPtr("2026-12-12T10:00:00+01:00")}}
		_, next, _, err := parknudge.Evaluate(ctx, []parknudge.Row{busy}, prev, baseOpts())
		Expect(err).NotTo(HaveOccurred())
		Expect(next).To(HaveKey("busy"))
	})

	It("never nudges a manager and writes no ledger entry for it", func() {
		opts := baseOpts()
		opts.Tier = &parknudge.Tier{
			Sessions: map[string]string{"m": "goal--some-subject"},
			Slugs:    map[string]struct{}{},
		}
		nudges, next, stats, err := parknudge.Evaluate(ctx,
			[]parknudge.Row{row("m", "watching", 40)}, parknudge.Ledger{}, opts)
		Expect(err).NotTo(HaveOccurred())
		Expect(nudges).To(BeEmpty())
		Expect(stats.Manager).To(Equal(1))
		Expect(stats.ManagerRows).To(HaveLen(1))
		Expect(stats.ManagerRows[0].Why).To(Equal("armed as goal--some-subject"))
		Expect(next).NotTo(HaveKey("m"))
	})

	It("excludes a row with a future park event and records why", func() {
		opts := baseOpts()
		opts.Parks = map[string]string{"p": "2026-12-12T23:00:00+01:00"}
		nudges, _, stats, err := parknudge.Evaluate(ctx,
			[]parknudge.Row{row("p", "watching", 40)}, parknudge.Ledger{}, opts)
		Expect(err).NotTo(HaveOccurred())
		Expect(nudges).To(BeEmpty())
		Expect(stats.ParkEvent).To(Equal(1))
		Expect(stats.ParkEventRows).To(HaveLen(1))
		Expect(stats.ParkEventRows[0].Recheck).To(Equal("2026-12-12T23:00:00+01:00"))
	})

	It("still nudges a row whose park event has expired, because it is due", func() {
		opts := baseOpts()
		// An expired recheck is absent from Parks by construction — the caller omits it.
		opts.Parks = map[string]string{}
		nudges, _, _, err := parknudge.Evaluate(ctx,
			[]parknudge.Row{row("due", "watching", 40)}, parknudge.Ledger{}, opts)
		Expect(err).NotTo(HaveOccurred())
		Expect(nudges).To(HaveLen(1))
	})

	It("suppresses a second nudge in the same episode, keyed on watching_since", func() {
		prev := parknudge.Ledger{"a": {Nudged: true, LastQuiet: 20, Episode: strPtr("2026-12-12T10:00:00+01:00")}}
		nudges, _, stats, err := parknudge.Evaluate(ctx,
			[]parknudge.Row{row("a", "watching", 45)}, prev, baseOpts())
		Expect(err).NotTo(HaveOccurred())
		Expect(nudges).To(BeEmpty())
		Expect(stats.Suppressed).To(Equal(1))
	})

	It("nudges again when the episode timestamp changed, even though the duration did not drop", func() {
		prev := parknudge.Ledger{"a": {Nudged: true, LastQuiet: 45, Episode: strPtr("2026-12-12T09:00:00+01:00")}}
		nudges, _, _, err := parknudge.Evaluate(ctx,
			[]parknudge.Row{row("a", "watching", 45)}, prev, baseOpts())
		Expect(err).NotTo(HaveOccurred())
		Expect(nudges).To(HaveLen(1))
	})

	It("falls back to the duration comparison when the reading carries no watching_since", func() {
		prev := parknudge.Ledger{"a": {Nudged: true, LastQuiet: 45, Episode: nil}}
		noEpisode := row("a", "watching", 45)
		noEpisode.WatchingSince = nil
		nudges, _, stats, err := parknudge.Evaluate(ctx, []parknudge.Row{noEpisode}, prev, baseOpts())
		Expect(err).NotTo(HaveOccurred())
		Expect(nudges).To(BeEmpty())
		Expect(stats.Suppressed).To(Equal(1))
	})

	It("skips a row whose watching_min could not be measured rather than reading it as 0", func() {
		unmeasured := row("u", "watching", 0)
		unmeasured.WatchingMin = nil
		nudges, _, stats, err := parknudge.Evaluate(ctx, []parknudge.Row{unmeasured}, parknudge.Ledger{}, baseOpts())
		Expect(err).NotTo(HaveOccurred())
		Expect(nudges).To(BeEmpty())
		Expect(stats.Within).To(Equal(0))
		Expect(stats.Over).To(Equal(0))
	})

	It("withholds an unanchored session and counts it apart from a failed search", func() {
		opts := baseOpts()
		opts.Anchor = func(ctx context.Context, sid string) (*string, error) { return nil, nil }
		_, _, stats, err := parknudge.Evaluate(ctx,
			[]parknudge.Row{row("a", "watching", 40)}, parknudge.Ledger{}, opts)
		Expect(err).NotTo(HaveOccurred())
		Expect(stats.Unanchored).To(Equal(1))
		Expect(stats.AnchorUnknown).To(Equal(0))
	})

	It("counts a failed anchor search as anchor-unknown and nudges nothing", func() {
		opts := baseOpts()
		opts.Anchor = func(ctx context.Context, sid string) (*string, error) {
			return nil, errors.New("vault unreadable")
		}
		nudges, _, stats, err := parknudge.Evaluate(ctx,
			[]parknudge.Row{row("a", "watching", 40)}, parknudge.Ledger{}, opts)
		Expect(err).NotTo(HaveOccurred())
		Expect(nudges).To(BeEmpty())
		Expect(stats.AnchorUnknown).To(Equal(1))
		Expect(stats.Unanchored).To(Equal(0))
	})

	It("names the anchored task in the message", func() {
		opts := baseOpts()
		opts.Anchor = alwaysAnchored("Port park-nudge Into Go")
		nudges, _, _, err := parknudge.Evaluate(ctx,
			[]parknudge.Row{row("a", "watching", 40)}, parknudge.Ledger{}, opts)
		Expect(err).NotTo(HaveOccurred())
		Expect(nudges).To(HaveLen(1))
		Expect(nudges[0].Message).To(ContainSubstring("--task 'Port park-nudge Into Go'"))
	})
})

var _ = Describe("CandidateSlugs", func() {
	It("tries both manager spellings against every branch", func() {
		slugs := parknudge.CandidateSlugs("Some Subject Goal Manager")
		Expect(slugs).To(ContainElement("goal--some-subject"))
		Expect(slugs).To(ContainElement("topic--some-subject"))
		Expect(slugs).To(ContainElement("fleet--some-subject"))
		Expect(slugs).To(ContainElement("task--some-subject"))
	})

	It("returns nothing for a name that slugifies to nothing", func() {
		Expect(parknudge.CandidateSlugs("!!!")).To(BeEmpty())
	})
})

var _ = Describe("ShellQuote", func() {
	It("leaves a safe string unchanged", func() {
		Expect(parknudge.ShellQuote("plain-task")).To(Equal("plain-task"))
	})

	It("quotes a title so the shell cannot expand it", func() {
		Expect(parknudge.ShellQuote("Cost $5 cleanup")).To(Equal(`'Cost $5 cleanup'`))
	})

	It("escapes an embedded single quote", func() {
		Expect(parknudge.ShellQuote("it's")).To(Equal(`'it'"'"'s'`))
	})
})
