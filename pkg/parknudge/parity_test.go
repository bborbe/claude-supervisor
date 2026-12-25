// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package parknudge_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/parknudge"
)

// fixtureRows is the reading used for the parity goldens below. It exercises the
// bucket gate, the idle-status gate, the threshold boundary and the anchor gate in
// one pass.
func fixtureRows() []parknudge.Row {
	return []parknudge.Row{
		{Bucket: "watching", SID: "s1", Name: "W One", Status: "idle", WatchingMin: intPtr(15), WatchingSince: strPtr("2026-12-14T10:00:00+01:00")},
		{Bucket: "watching", SID: "s2", Name: "W Two", Status: "idle", WatchingMin: intPtr(20), WatchingSince: strPtr("2026-12-14T10:00:00+01:00")},
		{Bucket: "idle", SID: "s3", Name: "Pusher", Status: "busy", WatchingMin: intPtr(40), WatchingSince: strPtr("2026-12-14T10:00:00+01:00")},
		{Bucket: "working", SID: "s4", Name: "Busy", Status: "busy", WatchingMin: intPtr(40), WatchingSince: strPtr("2026-12-14T10:00:00+01:00")},
		{Bucket: "watching", SID: "s5", Name: "Some Subject Goal Manager", Status: "idle", WatchingMin: intPtr(40), WatchingSince: strPtr("2026-12-14T10:00:00+01:00")},
		{Bucket: "watching", SID: "s6", Name: "Parked", Status: "idle", WatchingMin: intPtr(40), WatchingSince: strPtr("2026-12-14T10:00:00+01:00")},
	}
}

// fixtureOpts is the reference's inputs for the same six rows: s5 is a manager by
// its armed session id, s6 carries a future park event, s2 is unanchored.
func fixtureOpts() parknudge.Options {
	opts := baseOpts()
	opts.Tier = &parknudge.Tier{
		Sessions: map[string]string{"s5": "goal--some-subject"},
		Slugs:    map[string]struct{}{},
	}
	opts.Parks = map[string]string{"s6": "2026-12-14T23:00:00+01:00"}
	opts.Anchor = func(ctx context.Context, sid string) (*string, error) {
		if sid == "s2" {
			return nil, nil
		}
		task := "Task " + sid
		return &task, nil
	}
	return opts
}

var _ = Describe("Parity with the former scripts/park-nudge.py", func() {
	var ctx context.Context

	BeforeEach(func() { ctx = context.Background() })

	// Golden captured from the reference before its deletion on the same rows:
	//
	//	python3 scripts/park-nudge.py --activity /tmp/pn-parity/activity.json \
	//	  --state /tmp/pn-parity/ledger.json --dry-run
	//
	// s2 is over the threshold but unanchored, so the reference withheld it and
	// counted it apart. The anchor here returns (nil, nil) to reproduce that.
	It("renders the reference's summary line byte for byte", func() {
		_, _, stats, err := parknudge.Evaluate(ctx, fixtureRows(), parknudge.Ledger{}, fixtureOpts())
		Expect(err).NotTo(HaveOccurred())

		res := parknudge.Result{Nudges: nil, Stats: stats, Live: 6, LimitMin: 15}
		Expect(parknudge.SummaryLine(res)).To(Equal(
			"park-nudge: 0 nudged · 0 suppressed · 1 within 15m · 4 watching · 6 live · " +
				"1 manager-skipped · 1 park-event-skipped · 1 status-skipped · " +
				"1 unanchored-skipped · 0 anchor-unknown"))
	})

	// Golden captured by calling the reference's own nudge_text():
	//
	//	python3 -c "... m.nudge_text({'waits_on':'the deploy to finish'}, 20, 15,
	//	  '/x/session-self-exit.py', 'Cost $5 cleanup')"
	//
	// The park-event path is injected rather than baked, so the golden does not
	// carry a host-specific marketplace path. The exit command differs from the
	// reference on purpose: self-exit is a claude-wrapper subcommand now.
	It("renders the reference's nudge text byte for byte", func() {
		const pep = "park-event"
		row := parknudge.Row{WaitsOn: "the deploy to finish"}
		got := parknudge.NudgeText(row, 20, 15, "claude-wrapper self-exit", pep, "Cost $5 cleanup")

		expected := "PARK NOW: you have sat `watching` 20 min (limit 15 min) on: the deploy to finish. " +
			"A machine wait over 15 min parks and exits; it never holds a slot. " +
			"(a) Register the wait: `" + pep + " register --task 'Cost $5 cleanup' " +
			`--event "<the event you wait on>" --recheck "<re-check TIME, ISO-8601 with offset, ` +
			`e.g. 2026-11-04T23:45:00+01:00>"` + "`. " +
			"(b) Set `defer_date` to that re-check TIME with its offset: register writes it; confirm with " +
			"`vault-cli task get 'Cost $5 cleanup' defer_date`, and if it is not that instant run " +
			"`vault-cli task set 'Cost $5 cleanup' defer_date \"<same ISO-8601 instant>\"`. Never a bare date. " +
			"(c) Stop your watcher, then free the slot with `claude-wrapper self-exit` as your last call."
		Expect(got).To(Equal(expected))
	})

	It("falls back to the default waits text when the reading names no event", func() {
		got := parknudge.NudgeText(parknudge.Row{}, 20, 15, "/x/e.py", "/x/p.py", "T")
		Expect(got).To(ContainSubstring("on: the machine event your panel names."))
	})

	It("renders the reference's NUDGE line shape", func() {
		line := parknudge.NudgeLine(parknudge.Nudge{SID: "abc", Name: "worker-a", QuietMin: 42, Message: "hi"})
		Expect(line).To(Equal("NUDGE abc quiet 42m (worker-a) :: hi"))
	})

	It("renders the --json object with the reference's key names", func() {
		_, _, stats, err := parknudge.Evaluate(ctx, fixtureRows(), parknudge.Ledger{}, fixtureOpts())
		Expect(err).NotTo(HaveOccurred())

		var buf bytes.Buffer
		Expect(parknudge.RenderJSON(ctx, &buf, parknudge.Result{Stats: stats, Live: 6, LimitMin: 15})).To(Succeed())
		out := buf.String()
		for _, key := range []string{
			`"threshold_min"`, `"nudges"`, `"summary"`, `"watching"`, `"over"`,
			`"suppressed"`, `"within"`, `"manager"`, `"manager_rows"`,
			`"status_skipped"`, `"unanchored"`, `"anchor_unknown"`,
			`"park_event"`, `"park_event_rows"`,
		} {
			Expect(out).To(ContainSubstring(key))
		}

		// ⚠️ The stats must sit at the TOP level: the reference prints
		// `dict(threshold_min=…, nudges=…, summary=…, **stats)`, so a nested `"stats"`
		// object is a shape no consumer of the reference's output expects. A
		// substring check alone hides that, so parse and assert the level.
		var parsed map[string]any
		Expect(json.Unmarshal([]byte(out), &parsed)).To(Succeed())
		Expect(parsed).To(HaveKey("watching"))
		Expect(parsed).To(HaveKey("threshold_min"))
		Expect(parsed).NotTo(HaveKey("stats"))
	})
})

var _ = Describe("Ledger", func() {
	var ctx context.Context
	var dir string

	BeforeEach(func() {
		ctx = context.Background()
		dir = GinkgoT().TempDir()
	})

	It("treats a missing ledger as empty rather than an error", func() {
		ledger, err := parknudge.ReadLedger(ctx, filepath.Join(dir, "absent.json"))
		Expect(err).NotTo(HaveOccurred())
		Expect(ledger).To(BeEmpty())
	})

	It("round-trips an entry", func() {
		path := filepath.Join(dir, "ledger.json")
		in := parknudge.Ledger{"a": {Nudged: true, LastQuiet: 42, Episode: strPtr("2026-12-13T10:00:00+01:00")}}
		Expect(parknudge.WriteLedger(ctx, path, in)).To(Succeed())
		out, err := parknudge.ReadLedger(ctx, path)
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(HaveKey("a"))
		Expect(out["a"].LastQuiet).To(Equal(42))
		Expect(out["a"].Nudged).To(BeTrue())
	})

	It("refuses a zero-byte ledger rather than reading it as empty", func() {
		path := filepath.Join(dir, "empty.json")
		Expect(os.WriteFile(path, nil, 0o600)).To(Succeed())
		_, err := parknudge.ReadLedger(ctx, path)
		Expect(err).To(HaveOccurred())
	})

	It("refuses a ledger that is not an object rather than reading it as empty", func() {
		path := filepath.Join(dir, "bad.json")
		Expect(os.WriteFile(path, []byte("[]"), 0o600)).To(Succeed())
		_, err := parknudge.ReadLedger(ctx, path)
		Expect(err).To(HaveOccurred())
	})

	It("suppresses a re-nudge across two runs that share one ledger", func() {
		path := filepath.Join(dir, "ledger.json")
		opts := baseOpts()
		reading := []byte(`{"sessions":[{"bucket":"watching","sid":"a","name":"W","status":"idle","watching_min":40,"watching_since":"2026-12-13T10:00:00+01:00"}]}`)

		first, err := parknudge.Run(ctx, reading, opts, path, false)
		Expect(err).NotTo(HaveOccurred())
		Expect(first.Nudges).To(HaveLen(1))

		second, err := parknudge.Run(ctx, reading, opts, path, false)
		Expect(err).NotTo(HaveOccurred())
		Expect(second.Nudges).To(BeEmpty())
		Expect(second.Stats.Suppressed).To(Equal(1))
	})

	It("does not write the ledger on a dry run", func() {
		path := filepath.Join(dir, "ledger.json")
		reading := []byte(`{"sessions":[{"bucket":"watching","sid":"a","name":"W","status":"idle","watching_min":40,"watching_since":"2026-12-13T10:00:00+01:00"}]}`)
		_, err := parknudge.Run(ctx, reading, baseOpts(), path, true)
		Expect(err).NotTo(HaveOccurred())
		_, statErr := os.Stat(path)
		Expect(statErr).To(HaveOccurred())
	})

	It("refuses an unreadable reading rather than reporting zero", func() {
		_, err := parknudge.Run(ctx, []byte(`not json`), baseOpts(), filepath.Join(dir, "l.json"), true)
		Expect(err).To(HaveOccurred())
	})
})
