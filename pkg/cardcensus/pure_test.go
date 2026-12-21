// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package cardcensus_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/cardcensus"
)

func load[T any](path string) []T {
	raw, err := os.ReadFile(path)
	Expect(err).To(BeNil())
	var out []T
	Expect(json.Unmarshal(raw, &out)).To(BeNil())
	return out
}

var _ = Describe("card census", func() {
	It("agrees with the Python on every parse_ts case", func() {
		cases := load[struct {
			In  *string `json:"in"`
			Out *string `json:"out"`
		}]("testdata/parse_ts.json")
		Expect(len(cases)).To(BeNumerically(">=", 6))
		for _, c := range cases {
			in := ""
			if c.In != nil {
				in = *c.In
			}
			got := cardcensus.ParseTS(in)
			if c.Out == nil {
				Expect(got).To(BeNil(), in)
				continue
			}
			Expect(got).NotTo(BeNil(), in)
			// ⚠️ Compare INSTANTS: the Python's `isoformat()` keeps the original offset
			// (`+01:00`) while the parse is offset-preserving, so string equality would
			// fail on a correct parse. The instant is what every consumer uses.
			want, err := time.Parse(time.RFC3339, *c.Out)
			Expect(err).To(BeNil())
			Expect(got.Equal(want)).To(BeTrue(), in)
		}
	})

	It("agrees with the Python on every payload_text case", func() {
		cases := load[struct {
			Label string         `json:"label"`
			Item  map[string]any `json:"item"`
			Out   string         `json:"out"`
		}]("testdata/payload_text.json")
		Expect(len(cases)).To(BeNumerically(">=", 5))
		for _, c := range cases {
			Expect(cardcensus.PayloadText(c.Item)).To(Equal(c.Out), c.Label)
		}
	})

	It("agrees with the Python on every percentile case, nearest-rank", func() {
		cases := load[struct {
			Label    string    `json:"label"`
			Values   []float64 `json:"values"`
			Fraction float64   `json:"fraction"`
			Out      *float64  `json:"out"`
		}]("testdata/percentile.json")
		Expect(len(cases)).To(BeNumerically(">=", 6))
		for _, c := range cases {
			got := cardcensus.Percentile(c.Values, c.Fraction)
			if c.Out == nil {
				Expect(got).To(BeNil(), c.Label)
				continue
			}
			Expect(got).NotTo(BeNil(), c.Label)
			Expect(*got).To(Equal(*c.Out), c.Label)
		}
	})

	It("takes the nearest rank, never an interpolated one", func() {
		values := []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
		got := cardcensus.Percentile(values, 0.9)
		Expect(got).NotTo(BeNil())
		Expect(*got).To(Equal(float64(9)),
			"an interpolated p90 would name a latency no request had")
	})
})

var _ = Describe("the remaining pure readers", func() {
	It("agrees with the Python on every items_of case", func() {
		cases := load[struct {
			Label   string `json:"label"`
			Payload any    `json:"payload"`
			N       int    `json:"n"`
		}]("testdata/items_of.json")
		Expect(len(cases)).To(BeNumerically(">=", 6))
		for _, c := range cases {
			Expect(cardcensus.ItemsOf(c.Payload)).To(HaveLen(c.N), c.Label)
		}
	})

	It("agrees with the Python on every answerer_surface case", func() {
		cases := load[struct {
			In  *string `json:"in"`
			Out string  `json:"out"`
		}]("testdata/answerer_surface.json")
		Expect(len(cases)).To(BeNumerically(">=", 8))
		for _, c := range cases {
			item := map[string]any{}
			if c.In != nil {
				item["answered_by"] = *c.In
			}
			Expect(cardcensus.AnswererSurface(item)).To(Equal(c.Out), c.Out)
		}
	})

	It("agrees with the Python on every wait_seconds case", func() {
		cases := load[struct {
			Label string         `json:"label"`
			Item  map[string]any `json:"item"`
			Out   *float64       `json:"out"`
		}]("testdata/wait_seconds.json")
		Expect(len(cases)).To(BeNumerically(">=", 5))
		for _, c := range cases {
			got := cardcensus.WaitSeconds(c.Item)
			if c.Out == nil {
				Expect(got).To(BeNil(), c.Label)
				continue
			}
			Expect(got).NotTo(BeNil(), c.Label)
			Expect(*got).To(Equal(*c.Out), c.Label)
		}
	})

	It("bounds the routing_reason split to the enum, with <absent> for a card minted before the field", func() {
		Expect(cardcensus.RoutingReasonOf(map[string]any{})).To(Equal("<absent>"),
			"a pre-change card carries no routing_reason and is not guessed")
		Expect(cardcensus.RoutingReasonOf(map[string]any{"routing_reason": ""})).
			To(Equal("<absent>"))
		Expect(cardcensus.RoutingReasonOf(map[string]any{
			"routing_reason": "ownership-ledger-error",
		})).To(Equal("ownership-ledger-error"))
		Expect(cardcensus.RoutingReasonOf(map[string]any{
			"routing_reason": "  Ownership-No-Scope ",
		})).To(Equal("ownership-no-scope"))
		Expect(cardcensus.RoutingReasonOf(map[string]any{
			"routing_reason": "invented-by-a-stray-writer",
		})).To(Equal("<other>"), "the split is bounded, never raw text")
	})

	It("clamps a negative wait at zero rather than reporting it", func() {
		got := cardcensus.WaitSeconds(map[string]any{
			"asked_at": "2026-12-13T20:01:00Z", "answered_at": "2026-12-13T20:00:00Z",
		})
		Expect(got).NotTo(BeNil())
		Expect(*got).To(Equal(0.0),
			"a negative wait would drag an average down and hide a real slow card")
	})
})

var _ = Describe("producer classification", func() {
	manager := "12345678-1234-1234-1234-123456789abc"
	existsOnly := func(path string) bool { return path == manager+".json" }

	It("treats a session with no registry file as a WORKER", func() {
		Expect(cardcensus.IsManagerSession("aaaaaaaa-1234-1234-1234-123456789abc", existsOnly)).
			To(BeFalse(), "absence is the signal")
		Expect(cardcensus.IsManagerSession(manager, existsOnly)).To(BeTrue())
	})

	It("refuses to probe the filesystem for a malformed id", func() {
		called := false
		cardcensus.IsManagerSession("not-a-uuid", func(string) bool { called = true; return true })
		Expect(called).To(BeFalse(), "the uuid gate runs before any filesystem probe")
	})

	It("resolves a manager SESSION through the registry, never by the anchor", func() {
		// ⚠️ A session filed as `session` whose id is a registered manager is
		// manager-produced; keying role on the anchor exported the fleet manager as a
		// worker (measured 2026-11-11).
		Expect(cardcensus.ProducerClass(
			map[string]any{"producer_kind": "session", "producer_id": manager}, existsOnly)).
			To(Equal("manager-produced"))
		Expect(cardcensus.ProducerClass(
			map[string]any{"producer_kind": "session", "producer_id": "not-a-manager"}, existsOnly)).
			To(BeEmpty())
	})

	It("reads cron and manager directly", func() {
		Expect(cardcensus.ProducerClass(map[string]any{"producer_kind": "cron"}, existsOnly)).
			To(Equal("cron-produced"))
		Expect(cardcensus.ProducerClass(map[string]any{"producer_kind": "MANAGER"}, existsOnly)).
			To(Equal("manager-produced"))
	})
})

var _ = Describe("Classify", func() {
	noFiles := func(string) bool { return false }

	It("agrees with the Python on every captured case", func() {
		cases := load[struct {
			Label    string         `json:"label"`
			Item     map[string]any `json:"item"`
			Expected string         `json:"expected"`
		}]("testdata/classify.json")
		Expect(len(cases)).To(BeNumerically(">=", 12))

		// ⚠️ Assert the fixture covers many classes before trusting the loop.
		distinct := map[string]bool{}
		for _, c := range cases {
			distinct[c.Expected] = true
		}
		Expect(len(distinct)).To(BeNumerically(">=", 7), "the fixture must discriminate")

		for _, c := range cases {
			Expect(cardcensus.Classify(c.Item, noFiles)).To(Equal(c.Expected), c.Label)
		}
	})

	It("checks the tool-permission prefix BEFORE the irreversible verb", func() {
		// ⚠️ The verb inside a permission prompt describes the COMMAND, not the
		// decision's owner. If step 3 ran first this card would be operator-only.
		got := cardcensus.Classify(map[string]any{
			"payload": "Bash: rm -rf /tmp/x", "options": []any{},
		}, noFiles)
		Expect(got).To(Equal("routine-permission"))
	})

	It("puts a producer above a hook mirror", func() {
		// ⚠️ Producer first, so a card that is both lands in the producer class.
		got := cardcensus.Classify(map[string]any{
			"producer_kind": "cron", "provenance_class": "hook", "payload": "x",
		}, noFiles)
		Expect(got).To(Equal("cron-produced"))
	})
})

var _ = Describe("ResolveTier", func() {
	sid := "12345678-1234-1234-1234-123456789abc"

	It("reads an agent as a worker and leaves a manager unknown", func() {
		agent := func(string) (map[string]any, bool) {
			return map[string]any{"role": "agent"}, true
		}
		Expect(cardcensus.ResolveTier(map[string]any{"producer_id": sid}, agent)).
			To(Equal("worker"))

		// ⚠️ A manager's TIER is not recorded in the spawn ledger, so it stays unknown
		// rather than being guessed from a label.
		manager := func(string) (map[string]any, bool) {
			return map[string]any{"role": "manager"}, true
		}
		Expect(cardcensus.ResolveTier(map[string]any{"producer_id": sid}, manager)).
			To(Equal("unknown"))
	})

	It("returns unknown for a malformed id or a missing record", func() {
		called := false
		cardcensus.ResolveTier(map[string]any{"producer_id": "not-a-uuid"},
			func(string) (map[string]any, bool) { called = true; return nil, false })
		Expect(called).To(BeFalse(), "the uuid gate runs before any read")

		Expect(cardcensus.ResolveTier(map[string]any{"producer_id": sid},
			func(string) (map[string]any, bool) { return nil, false })).
			To(Equal("unknown"))
	})
})

var _ = Describe("Aggregate", func() {
	deps := cardcensus.AggregateDeps{
		Exists:     func(string) bool { return false },
		ReadRecord: func(string) (map[string]any, bool) { return nil, false },
	}

	It("agrees with the Python on every class", func() {
		raw, err := os.ReadFile("testdata/aggregate.json")
		Expect(err).To(BeNil())
		var fixture struct {
			Items    []map[string]any `json:"items"`
			Expected []struct {
				Class     string         `json:"class"`
				Count     int            `json:"count"`
				Percent   float64        `json:"percent"`
				Answered  int            `json:"answered"`
				Median    *float64       `json:"median"`
				P90       *float64       `json:"p90"`
				Answerers map[string]int `json:"answerers"`
				Tiers     map[string]int `json:"tiers"`
			} `json:"expected"`
		}
		Expect(json.Unmarshal(raw, &fixture)).To(BeNil())

		got := cardcensus.Aggregate(fixture.Items, deps)
		Expect(got).To(HaveLen(len(fixture.Expected)),
			"EVERY class appears, including empty ones")
		for index, want := range fixture.Expected {
			Expect(got[index].Class).To(Equal(want.Class))
			Expect(got[index].Count).To(Equal(want.Count), want.Class)
			Expect(got[index].Percent).To(Equal(want.Percent), want.Class)
			Expect(got[index].Answered).To(Equal(want.Answered), want.Class)
			Expect(got[index].Answerers).To(Equal(want.Answerers), want.Class)
			Expect(got[index].Tiers).To(Equal(want.Tiers), want.Class)
		}
	})

	It("reports 0.0 percent per class for an empty census, never dividing by zero", func() {
		rows := cardcensus.Aggregate(nil, deps)
		Expect(rows).To(HaveLen(len(cardcensus.Classes)))
		for _, row := range rows {
			Expect(row.Count).To(Equal(0))
			Expect(row.Percent).To(Equal(0.0))
		}
	})

	It("splits each class by routing_reason alongside the answerers and tiers", func() {
		rows := cardcensus.Aggregate([]map[string]any{
			{"interrupt_class": "approve", "payload": "fine",
				"options":        []any{map[string]any{"value": "a"}},
				"routing_reason": "approve-script-file"},
			{"interrupt_class": "approve", "payload": "fine",
				"options":        []any{map[string]any{"value": "a"}},
				"routing_reason": "ownership-ledger-error"},
			{"interrupt_class": "approve", "payload": "fine",
				"options": []any{map[string]any{"value": "a"}}},
		}, deps)
		var answerable cardcensus.ClassRow
		for _, row := range rows {
			if row.Class == "manager-answerable" {
				answerable = row
			}
		}
		Expect(answerable.Count).To(Equal(3))
		Expect(answerable.RoutingReasons).To(Equal(map[string]int{
			"approve-script-file":    1,
			"ownership-ledger-error": 1,
			"<absent>":               1,
		}))
	})
})

var _ = Describe("RenderMarkdown", func() {
	It("is byte-identical to the Python's report", func() {
		want, err := os.ReadFile("testdata/render_markdown.txt")
		Expect(err).To(BeNil())

		items := []map[string]any{
			{"interrupt_class": "approve", "payload": "fine",
				"options":     []any{map[string]any{"value": "a"}},
				"asked_at":    "2026-12-13T20:00:00Z",
				"answered_at": "2026-12-13T20:00:30Z", "answered_by": "operator"},
			{"payload": "nothing", "options": []any{}},
		}
		rows := cardcensus.Aggregate(items, cardcensus.AggregateDeps{
			Exists:     func(string) bool { return false },
			ReadRecord: func(string) (map[string]any, bool) { return nil, false },
		})
		got := cardcensus.RenderMarkdown(rows, cardcensus.Meta{
			Since: "2026-12-13T00:00:00Z", Until: "2026-12-13T23:59:59Z",
			Total: 2, Pages: 1,
		})
		Expect(got).To(Equal(string(want)))
	})

	It("renders an unanswered wait as a dash, never 0s", func() {
		rows := cardcensus.Aggregate([]map[string]any{{"payload": "x", "options": []any{}}},
			cardcensus.AggregateDeps{
				Exists:     func(string) bool { return false },
				ReadRecord: func(string) (map[string]any, bool) { return nil, false },
			})
		got := cardcensus.RenderMarkdown(rows, cardcensus.Meta{Total: 1})
		Expect(got).To(ContainSubstring("| - |"),
			"0s would read as 'answered instantly', which is the collapse of no-data into a measurement")
	})
})

var _ = Describe("CSVRows", func() {
	It("agrees with the Python's CSV, cell for cell", func() {
		raw, err := os.ReadFile("testdata/write_csv.json")
		Expect(err).To(BeNil())
		var fixture struct {
			Items []map[string]any `json:"items"`
			CSV   string           `json:"csv"`
		}
		Expect(json.Unmarshal(raw, &fixture)).To(BeNil())

		deps := cardcensus.AggregateDeps{
			Exists:     func(string) bool { return false },
			ReadRecord: func(string) (map[string]any, bool) { return nil, false },
		}
		rows := cardcensus.CSVRows(fixture.Items, deps)

		var out strings.Builder
		writeLine := func(cells []string) {
			out.WriteString(strings.Join(cells, ","))
			out.WriteString("\n")
		}
		writeLine(cardcensus.CSVHeader)
		for _, row := range rows {
			writeLine(row)
		}
		Expect(out.String()).To(Equal(fixture.CSV))
	})

	It("never writes a payload", func() {
		// ⚠️ The CSV is shared; a payload can carry an operator's own words.
		rows := cardcensus.CSVRows([]map[string]any{
			{"item_id": "i", "payload": "SECRET OPERATOR TEXT", "options": []any{}},
		}, cardcensus.AggregateDeps{
			Exists:     func(string) bool { return false },
			ReadRecord: func(string) (map[string]any, bool) { return nil, false },
		})
		joined := strings.Join(rows[0], ",")
		Expect(joined).NotTo(ContainSubstring("SECRET"))
	})
})

var _ = Describe("FetchUntil", func() {
	stop := func(s string) *time.Time {
		ts, err := time.Parse(time.RFC3339, s)
		Expect(err).To(BeNil())
		return &ts
	}

	It("stops once a page's oldest card predates the window", func() {
		page := []map[string]any{
			{"item_id": "a", "asked_at": "2026-12-13T20:00:00Z"},
			{"item_id": "b", "asked_at": "2026-12-01T00:00:00Z"},
		}
		items, meta, err := cardcensus.FetchUntil(stop("2026-12-10T00:00:00Z"), 10, 5,
			func(limit, offset int) ([]map[string]any, error) {
				if offset == 0 {
					return page, nil
				}
				return nil, nil
			})
		Expect(err).To(BeNil())
		Expect(items).To(HaveLen(2))
		Expect(meta.Complete).To(BeTrue())
		Expect(meta.Pages).To(Equal(1), "one page covered the window")
	})

	It("REFUSES a truncated read rather than returning a partial census", func() {
		// ⚠️ A truncated history renders as a smaller, plausible census and is
		// indistinguishable from a quiet window.
		_, meta, err := cardcensus.FetchUntil(stop("2026-01-01T00:00:00Z"), 2, 2,
			func(limit, offset int) ([]map[string]any, error) {
				return []map[string]any{
					{"item_id": "x" + strconv.Itoa(offset), "asked_at": "2026-12-13T20:00:00Z"},
					{"item_id": "y" + strconv.Itoa(offset), "asked_at": "2026-12-13T20:00:00Z"},
				}, nil
			})
		Expect(err).To(BeNil())
		Expect(meta.Refused).NotTo(BeEmpty())
		Expect(meta.Complete).To(BeFalse())
	})

	It("de-duplicates a repeated id and counts it as shifted, never refusing", func() {
		calls := 0
		_, meta, err := cardcensus.FetchUntil(stop("2026-01-01T00:00:00Z"), 2, 3,
			func(limit, offset int) ([]map[string]any, error) {
				calls++
				if calls == 1 {
					return []map[string]any{
						{"item_id": "same", "asked_at": "2026-12-13T20:00:00Z"},
						{"item_id": "b", "asked_at": "2026-12-13T20:00:00Z"},
					}, nil
				}
				if calls == 2 {
					return []map[string]any{
						{"item_id": "same", "asked_at": "2026-12-13T20:00:00Z"},
						{"item_id": "c", "asked_at": "2026-12-13T20:00:00Z"},
					}, nil
				}
				return nil, nil
			})
		Expect(err).To(BeNil())
		Expect(meta.Shifted).To(Equal(1), "a live store's index moves under a pager")
		Expect(meta.Refused).To(BeEmpty())
	})
})

var _ = Describe("Main", func() {
	deps := func(out *bytes.Buffer, fetch func(int, int) ([]map[string]any, error)) cardcensus.MainDeps {
		return cardcensus.MainDeps{
			Stdout: out, Stderr: &bytes.Buffer{},
			Exists:     func(string) bool { return false },
			ReadRecord: func(string) (map[string]any, bool) { return nil, false },
			Fetch: func(_ string, limit, offset int) ([]map[string]any, error) {
				if fetch == nil {
					return nil, nil
				}
				return fetch(limit, offset)
			},
		}
	}

	It("refuses an unparseable start with exit 2", func() {
		var out bytes.Buffer
		Expect(cardcensus.Main([]string{"--start", "not-a-date"}, deps(&out, nil))).
			To(Equal(2), "2 is REFUSED, distinct from 1 FAILED")
	})

	It("refuses a non-positive day count", func() {
		var out bytes.Buffer
		Expect(cardcensus.Main([]string{"--start", "2026-12-13T00:00:00Z", "--days", "0"},
			deps(&out, nil))).To(Equal(2))
	})

	It("refuses a truncated read rather than reporting a smaller census", func() {
		var out bytes.Buffer
		code := cardcensus.Main(
			[]string{"--start", "2026-12-13T00:00:00Z", "--page-size", "2", "--max-pages", "1"},
			deps(&out, func(limit, offset int) ([]map[string]any, error) {
				return []map[string]any{
					{"item_id": "a", "asked_at": "2026-12-13T20:00:00Z"},
					{"item_id": "b", "asked_at": "2026-12-13T20:00:00Z"},
				}, nil
			}))
		Expect(code).To(Equal(2), "a truncated read is REFUSED, never a quiet-looking report")
	})

	It("renders the report for a complete read", func() {
		var out bytes.Buffer
		code := cardcensus.Main([]string{"--start", "2026-12-13T00:00:00Z"},
			deps(&out, func(limit, offset int) ([]map[string]any, error) {
				if offset > 0 {
					return nil, nil
				}
				return []map[string]any{
					{"item_id": "a", "payload": "x", "options": []any{},
						"asked_at": "2026-12-13T20:00:00Z"},
				}, nil
			}))
		Expect(code).To(Equal(0))
		Expect(out.String()).To(ContainSubstring("Attention card census"))
	})

	It("fails with exit 1 when the store fetch errors", func() {
		var out bytes.Buffer
		code := cardcensus.Main([]string{"--start", "2026-12-13T00:00:00Z"},
			deps(&out, func(limit, offset int) ([]map[string]any, error) {
				return nil, fmt.Errorf("boom")
			}))
		Expect(code).To(Equal(1), "a store error is FAILED, never an empty census")
	})
})
