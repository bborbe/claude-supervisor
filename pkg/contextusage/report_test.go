// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package contextusage_test

import (
	"bytes"
	"encoding/json"
	"os"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/contextusage"
)

const fixedNow = 1_800_000_000.0

type reportCase struct {
	Label    string                    `json:"label"`
	Argv     []string                  `json:"argv"`
	Ctx      map[string]map[string]any `json:"ctx"`
	Live     []string                  `json:"live"`
	Sessions []string                  `json:"sessions"`
	Out      string                    `json:"out"`
	Code     int                       `json:"code"`
}

func loadReportCases() []reportCase {
	raw, err := os.ReadFile("testdata/report.json")
	Expect(err).To(BeNil())
	var cases []reportCase
	Expect(json.Unmarshal(raw, &cases)).To(BeNil())
	return cases
}

func toSet(ids []string) map[string]bool {
	if ids == nil {
		return nil
	}
	set := map[string]bool{}
	for _, id := range ids {
		set[id] = true
	}
	return set
}

var _ = Describe("context-usage report parity", func() {
	It("renders every captured arm byte for byte", func() {
		cases := loadReportCases()
		Expect(cases).NotTo(BeEmpty())

		// The fixture must discriminate: the empty arm and a multi-row arm both appear.
		lines := map[int]bool{}
		for _, c := range cases {
			lines[len(c.Out)] = true
		}
		Expect(len(lines)).To(BeNumerically(">=", 4), "the arms must differ in size")

		for _, c := range cases {
			opts := contextusage.Options{Threshold: 70}
			for i := 0; i < len(c.Argv); i++ {
				switch c.Argv[i] {
				case "--compactable":
					opts.Compactable = true
				case "--threshold-tokens":
					v, err := strconv.ParseFloat(c.Argv[i+1], 64)
					Expect(err).To(BeNil())
					opts.Tokens = &v
					i++
				case "--over":
					v, err := strconv.ParseFloat(c.Argv[i+1], 64)
					Expect(err).To(BeNil())
					opts.Over = &v
					i++
				}
			}
			rows := contextusage.BuildRows(contextusage.RowDeps{
				Context: c.Ctx, Needs: map[string]map[string]any{
					"aaaa1111-0000-0000-0000-000000000001": {"kind": "permission", "detail": "needs input"},
				},
				Tools: map[string]map[string]any{},
				Live:  toSet(c.Live), Sessions: toSet(c.Sessions),
				Self: "zzzz9999-0000-0000-0000-000000000009",
			})
			var out bytes.Buffer
			Expect(contextusage.Render(&out, rows, opts, toSet(c.Live), toSet(c.Sessions), fixedNow)).
				To(Equal(c.Code), c.Label)
			Expect(out.String()).To(Equal(c.Out), c.Label)
		}
	})

	It("prints this session's own fill level from the self_pct fixture", func() {
		raw, err := os.ReadFile("testdata/self_pct.json")
		Expect(err).To(BeNil())
		var cases []struct {
			Label string                    `json:"label"`
			Ctx   map[string]map[string]any `json:"ctx"`
			SID   string                    `json:"sid"`
			Out   string                    `json:"out"`
			Code  int                       `json:"code"`
		}
		Expect(json.Unmarshal(raw, &cases)).To(BeNil())
		Expect(cases).NotTo(BeEmpty())
		for _, c := range cases {
			var out bytes.Buffer
			Expect(contextusage.SelfPct(&out, c.Ctx, c.SID)).To(Equal(c.Code), c.Label)
			Expect(out.String()).To(Equal(c.Out), c.Label)
		}
	})

	It("marks the busy, blocked and self rows and lists an idle candidate", func() {
		ctx := map[string]map[string]any{
			"aaaa0001-0000-0000-0000-000000000001": {"used_percentage": 80.0, "pane": "7", "session_name": "Busy", "ts": fixedNow - 60, "context_window_size": 1000000},
			"aaaa0002-0000-0000-0000-000000000002": {"used_percentage": 80.0, "pane": "8", "session_name": "Blocked", "ts": fixedNow - 60, "context_window_size": 1000000},
			"aaaa0003-0000-0000-0000-000000000003": {"used_percentage": 80.0, "pane": "9", "session_name": "Me", "ts": fixedNow - 60, "context_window_size": 1000000},
			"aaaa0004-0000-0000-0000-000000000004": {"used_percentage": 80.0, "pane": "10", "session_name": "Idle", "ts": fixedNow - 60, "context_window_size": 1000000},
		}
		needs := map[string]map[string]any{
			"aaaa0002-0000-0000-0000-000000000002": {"kind": "permission"},
		}
		tools := map[string]map[string]any{
			"aaaa0001-0000-0000-0000-000000000001": {"pane": "7"},
		}
		live := toSet([]string{"7", "8", "9", "10"})
		sessions := toSet([]string{
			"aaaa0001-0000-0000-0000-000000000001",
			"aaaa0002-0000-0000-0000-000000000002",
			"aaaa0003-0000-0000-0000-000000000003",
			"aaaa0004-0000-0000-0000-000000000004",
		})
		rows := contextusage.BuildRows(contextusage.RowDeps{
			Context: ctx, Needs: needs, Tools: tools,
			Live: live, Sessions: sessions,
			Self: "aaaa0003-0000-0000-0000-000000000003",
		})
		var out bytes.Buffer
		Expect(contextusage.Render(&out, rows, contextusage.Options{Threshold: 70}, live, sessions, fixedNow)).
			To(Equal(0))
		text := out.String()
		Expect(text).To(ContainSubstring("⚙"))
		Expect(text).To(ContainSubstring("⌛"))
		Expect(text).To(ContainSubstring("this session — never a candidate"))
		Expect(text).To(ContainSubstring("♻️  Compaction candidates (1)"))
		Expect(text).To(ContainSubstring("Idle"))
	})
})
