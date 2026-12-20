// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// adoptParityRow is one captured `scripts/adopt-orphans.py` helper call: the
// function, its input, and the Python's own answer.
type adoptParityRow struct {
	Name  string          `json:"name"`
	Fn    string          `json:"fn"`
	Input json.RawMessage `json:"input"`
	Got   json.RawMessage `json:"got"`
}

// adoptStrandedLedgerRow is one fixture ledger row. `parent_session` is the
// legacy file spelling the Python still accepts beside `spawner_session_id`.
type adoptStrandedLedgerRow struct {
	SessionID        string `json:"session_id"`
	Role             string `json:"role"`
	SpawnerSessionID string `json:"spawner_session_id"`
	ParentSession    string `json:"parent_session"`
}

type adoptStrandedInput struct {
	Ledger []adoptStrandedLedgerRow `json:"ledger"`
	Live   []string                 `json:"live"`
}

type adoptAlreadyOwnedInput struct {
	Worker string            `json:"worker"`
	Claims map[string]string `json:"claims"`
	Live   []string          `json:"live"`
}

type adoptResolveAdopterInput struct {
	Exited   string            `json:"exited"`
	Live     []string          `json:"live"`
	SelfID   string            `json:"self_id"`
	Subjects map[string]string `json:"subjects"`
}

func readAdoptGoldenRows() []adoptParityRow {
	file, err := os.Open("testdata/adopt-orphans/golden.jsonl")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	defer file.Close()
	var rows []adoptParityRow
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var row adoptParityRow
		gomega.Expect(json.Unmarshal([]byte(line), &row)).To(gomega.Succeed())
		rows = append(rows, row)
	}
	gomega.Expect(scanner.Err()).NotTo(gomega.HaveOccurred())
	return rows
}

func readAdoptHeldOutRows() []adoptParityRow {
	data, err := os.ReadFile("testdata/adopt-orphans/held_out.json")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var rows []adoptParityRow
	gomega.Expect(json.Unmarshal(data, &rows)).To(gomega.Succeed())
	return rows
}

func adoptLiveSet(ids []string) map[string]bool {
	live := make(map[string]bool, len(ids))
	for _, id := range ids {
		live[id] = true
	}
	return live
}

func runAdoptParityRow(row adoptParityRow) any {
	switch row.Fn {
	case "stranded_workers":
		var in adoptStrandedInput
		gomega.Expect(json.Unmarshal(row.Input, &in)).To(gomega.Succeed())
		rows := make([]LedgerAdoptRow, 0, len(in.Ledger))
		for _, entry := range in.Ledger {
			rows = append(rows, LedgerAdoptRow{
				SessionID:        entry.SessionID,
				Role:             entry.Role,
				SpawnerSessionID: entry.SpawnerSessionID,
				ParentSessionID:  entry.ParentSession,
			})
		}
		return strandedWorkers(rows, adoptLiveSet(in.Live))
	case "already_owned":
		var in adoptAlreadyOwnedInput
		gomega.Expect(json.Unmarshal(row.Input, &in)).To(gomega.Succeed())
		return alreadyOwned(in.Claims[in.Worker], adoptLiveSet(in.Live))
	case "resolve_adopter":
		var in adoptResolveAdopterInput
		gomega.Expect(json.Unmarshal(row.Input, &in)).To(gomega.Succeed())
		adopter, how := resolveAdopter(
			in.Exited, adoptLiveSet(in.Live), in.SelfID,
			func(id string) string { return normaliseSubject(in.Subjects[id]) },
		)
		return []string{adopter, how}
	default:
		ginkgo.Fail("unknown adopt-orphans helper " + row.Fn)
		return nil
	}
}

func replayAdoptRows(rows []adoptParityRow) {
	gomega.Expect(rows).NotTo(gomega.BeEmpty())
	var failures []string
	for _, row := range rows {
		got, err := json.Marshal(runAdoptParityRow(row))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		matched, matchErr := gomega.MatchJSON(row.Got).Match(string(got))
		gomega.Expect(matchErr).NotTo(gomega.HaveOccurred())
		if !matched {
			failures = append(failures, fmt.Sprintf("%s: got %s, want %s", row.Name, got, row.Got))
		}
	}
	gomega.Expect(failures).To(gomega.BeEmpty())
}

var _ = ginkgo.Describe("adopt-orphans helper parity", func() {
	ginkgo.It("replays every golden row captured from the Python", func() {
		replayAdoptRows(readAdoptGoldenRows())
	})

	ginkgo.It("replays every held-out row captured from the Python", func() {
		replayAdoptRows(readAdoptHeldOutRows())
	})
})
