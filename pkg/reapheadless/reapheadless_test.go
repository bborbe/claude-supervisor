// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reapheadless

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

type fixtureRow struct {
	Fn    string          `json:"fn"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
	Got   json.RawMessage `json:"got"`
}

var _ = ginkgo.Describe("reap-idle-headless pure layer parity", func() {
	fixtures := filepath.Join("testdata")

	readGolden := func() []fixtureRow {
		raw, err := os.ReadFile(filepath.Join(fixtures, "golden.jsonl"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		rows := make([]fixtureRow, 0)
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var row fixtureRow
			gomega.Expect(json.Unmarshal([]byte(line), &row)).To(gomega.Succeed())
			rows = append(rows, row)
		}
		return rows
	}

	readHeldOut := func() []fixtureRow {
		raw, err := os.ReadFile(filepath.Join(fixtures, "held_out.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var rows []fixtureRow
		gomega.Expect(json.Unmarshal(raw, &rows)).To(gomega.Succeed())
		return rows
	}

	replay := func(row fixtureRow) {
		switch row.Fn {
		case "is_helper":
			var in struct {
				Args string `json:"args"`
			}
			decodeNumbers(row.Input, &in)
			var want bool
			gomega.Expect(json.Unmarshal(row.Got, &want)).To(gomega.Succeed())
			gomega.Expect(IsHelper(in.Args)).To(gomega.Equal(want), row.Name)
		case "idle_seconds":
			var in struct {
				Rec map[string]any `json:"rec"`
				Now float64        `json:"now"`
			}
			decodeNumbers(row.Input, &in)
			got, ok := IdleSeconds(in.Rec, in.Now)
			assertOptionalFloat(row, got, ok)
		case "question_age_seconds":
			var in struct {
				Question any     `json:"question"`
				Now      float64 `json:"now"`
			}
			decodeNumbers(row.Input, &in)
			got, ok := QuestionAgeSeconds(in.Question, in.Now)
			assertOptionalFloat(row, got, ok)
		case "transcript_path":
			var in struct {
				Cwd         string `json:"cwd"`
				SessionID   string `json:"session_id"`
				ProjectsDir string `json:"projects_dir"`
			}
			gomega.Expect(json.Unmarshal(row.Input, &in)).To(gomega.Succeed())
			var want string
			gomega.Expect(json.Unmarshal(row.Got, &want)).To(gomega.Succeed())
			gomega.Expect(TranscriptPath(in.Cwd, in.SessionID, in.ProjectsDir)).
				To(gomega.Equal(want), row.Name)
		case "stale_busy":
			var in struct {
				Wrapper  map[string]any `json:"wrapper"`
				InFlight *string        `json:"in_flight"`
			}
			decodeNumbers(row.Input, &in)
			var want bool
			gomega.Expect(json.Unmarshal(row.Got, &want)).To(gomega.Succeed())
			gomega.Expect(StaleBusy(in.Wrapper, in.InFlight)).To(gomega.Equal(want), row.Name)
		case "leaked_pending_turn":
			var in struct {
				Wrapper  map[string]any `json:"wrapper"`
				InFlight *string        `json:"in_flight"`
			}
			decodeNumbers(row.Input, &in)
			var want bool
			gomega.Expect(json.Unmarshal(row.Got, &want)).To(gomega.Succeed())
			gomega.Expect(LeakedPendingTurn(in.Wrapper, in.InFlight)).To(gomega.Equal(want), row.Name)
		case "guard":
			var in struct {
				Rec           map[string]any   `json:"rec"`
				Now           float64          `json:"now"`
				Alive         bool             `json:"alive"`
				Wrapper       map[string]any   `json:"wrapper"`
				Cards         []map[string]any `json:"cards"`
				CardsReadable bool             `json:"cards_readable"`
				Children      []string         `json:"children"`
				InFlight      *string          `json:"in_flight"`
			}
			decodeNumbers(row.Input, &in)
			token, detail, ok := Guard(in.Rec, Readings{
				Now:           in.Now,
				PidAlive:      in.Alive,
				Wrapper:       in.Wrapper,
				Cards:         in.Cards,
				CardsReadable: in.CardsReadable,
				Children:      in.Children,
				InFlight:      in.InFlight,
			})
			if string(row.Got) == "null" {
				gomega.Expect(ok).To(gomega.BeTrue(), row.Name+" expected clear")
				return
			}
			var want struct {
				Token  string `json:"token"`
				Detail string `json:"detail"`
			}
			gomega.Expect(json.Unmarshal(row.Got, &want)).To(gomega.Succeed())
			gomega.Expect(ok).To(gomega.BeFalse(), row.Name)
			gomega.Expect(token).To(gomega.Equal(want.Token), row.Name+" token")
			gomega.Expect(detail).To(gomega.Equal(want.Detail), row.Name+" detail")
		default:
			ginkgo.Fail("unknown fixture fn: " + row.Fn)
		}
	}

	ginkgo.It("matches the Python reference on every golden case", func() {
		rows := readGolden()
		gomega.Expect(rows).To(gomega.HaveLen(65))
		for _, row := range rows {
			replay(row)
		}
	})

	ginkgo.It("matches the held-out Python cases not in the golden table", func() {
		rows := readHeldOut()
		gomega.Expect(rows).To(gomega.HaveLen(6))
		for _, row := range rows {
			replay(row)
		}
	})
})

// assertOptionalFloat compares an (float, ok) result against the fixture's got
// value, which is null when the Python returned None.
func assertOptionalFloat(row fixtureRow, got float64, ok bool) {
	if string(row.Got) == "null" {
		gomega.Expect(ok).To(gomega.BeFalse(), row.Name+" expected None")
		return
	}
	gomega.Expect(ok).To(gomega.BeTrue(), row.Name+" expected a number")
	var want json.Number
	dec := json.NewDecoder(bytes.NewReader(row.Got))
	dec.UseNumber()
	gomega.Expect(dec.Decode(&want)).To(gomega.Succeed())
	wantFloat, err := strconv.ParseFloat(want.String(), 64)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(got).To(gomega.BeNumerically("~", wantFloat, 1e-9), row.Name)
}

// decodeNumbers decodes JSON keeping numbers as json.Number, so integer and
// float inputs keep their Python types.
func decodeNumbers(raw json.RawMessage, out any) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	gomega.Expect(dec.Decode(out)).To(gomega.Succeed())
}
