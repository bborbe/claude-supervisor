// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// oldReadTabLastClose is the forward whole-tail scan ReadTabLastClose replaced,
// kept as the parity oracle.
func oldReadTabLastClose(dir, sessionID string) (*TabCloseLine, bool) {
	if dir == "" || sessionID == "" {
		return nil, false
	}
	data, err := readFileTail(filepath.Join(dir, sessionID+tabEventsSuffix), tabStateTailBytes)
	if err != nil {
		return nil, false
	}
	opens := map[string]tabEventLine{}
	var last *tabEventLine
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		var event tabEventLine
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			continue
		}
		if event.Type == "open" {
			opens[event.ItemID] = event
			continue
		}
		if event.ClosedBy != "" {
			copied := event
			last = &copied
		}
	}
	if last == nil {
		return nil, false
	}
	open, hasOpen := opens[last.ItemID]
	closeLine := &TabCloseLine{
		ItemID:       last.ItemID,
		ClosedBy:     last.ClosedBy,
		TS:           last.TS,
		Forward:      last.Forward,
		SupersededBy: last.SupersededBy,
	}
	closeLine.QuestionID = tabQuestionIDForOpen(sessionID, open)
	if closeLine.QuestionID == "" {
		closeLine.QuestionID = last.ItemID
	}
	if hasOpen {
		closeLine.Open = tabOpenItemFromLine(open)
		closeLine.Transcript = open.Transcript
	}
	if last.SupersededBy != "" {
		if superseded, ok := opens[last.SupersededBy]; ok {
			closeLine.SupersededKind = superseded.Kind
		}
	}
	return closeLine, true
}

var _ = ginkgo.Describe("ReadTabLastClose backward scan", func() {
	ginkgo.DescribeTable("matches the forward whole-tail scan",
		func(lines []string) {
			dir := ginkgo.GinkgoT().TempDir()
			path := filepath.Join(dir, "sid"+tabEventsSuffix)
			gomega.Expect(os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o644)).To(gomega.Succeed())

			want, wantOK := oldReadTabLastClose(dir, "sid")
			got, gotOK := ReadTabLastClose(dir, "sid")
			gomega.Expect(gotOK).To(gomega.Equal(wantOK))
			gomega.Expect(got).To(gomega.Equal(want))
		},
		ginkgo.Entry("empty file", nil),
		ginkgo.Entry("open only", []string{`{"type":"open","item_id":"i1","tool_use_id":"t1"}`}),
		ginkgo.Entry("open then close", []string{
			`{"type":"open","item_id":"i1","tool_use_id":"t1"}`,
			`{"item_id":"i1","closed_by":"operator"}`,
		}),
		ginkgo.Entry("newest close wins", []string{
			`{"type":"open","item_id":"i1","tool_use_id":"t1"}`,
			`{"item_id":"i1","closed_by":"operator"}`,
			`{"type":"open","item_id":"i2","kind":"question","event":"Stop","ts":1700000000.5}`,
			`{"item_id":"i2","closed_by":"timeout"}`,
		}),
		ginkgo.Entry("close with no open line", []string{
			`{"item_id":"i9","closed_by":"operator"}`,
		}),
		ginkgo.Entry("open carrying closed_by is not a close", []string{
			`{"type":"open","item_id":"i1","tool_use_id":"t1"}`,
			`{"type":"open","item_id":"i2","closed_by":"x"}`,
		}),
		ginkgo.Entry("malformed lines skipped", []string{
			`not json`,
			`{"type":"open","item_id":"i1","tool_use_id":"t1"}`,
			`{"item_id":`,
			`{"item_id":"i1","closed_by":"operator"}`,
			`garbage`,
		}),
		ginkgo.Entry("last open for the item id wins", []string{
			`{"type":"open","item_id":"i1","tool_use_id":"t1"}`,
			`{"type":"open","item_id":"i1","tool_use_id":"t2"}`,
			`{"item_id":"i1","closed_by":"operator"}`,
		}),
		ginkgo.Entry("open after the close still maps the id", []string{
			`{"item_id":"i1","closed_by":"operator"}`,
			`{"type":"open","item_id":"i1","tool_use_id":"t3"}`,
		}),
		ginkgo.Entry("close before trailing blank lines", []string{
			`{"type":"open","item_id":"i1","tool_use_id":"t1"}`,
			`{"item_id":"i1","closed_by":"operator"}`,
			``, ``,
		}),
	)
})
