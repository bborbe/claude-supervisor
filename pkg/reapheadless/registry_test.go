// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reapheadless

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

type registryFixtureRow struct {
	Fn    string          `json:"fn"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
	Got   json.RawMessage `json:"got"`
}

var _ = ginkgo.Describe("reap-idle-headless registry and transcript parity", func() {
	fixtures := filepath.Join("testdata")

	readGolden := func() []registryFixtureRow {
		raw, err := os.ReadFile(filepath.Join(fixtures, "registry_golden.jsonl"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		rows := make([]registryFixtureRow, 0)
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var row registryFixtureRow
			gomega.Expect(json.Unmarshal([]byte(line), &row)).To(gomega.Succeed())
			rows = append(rows, row)
		}
		return rows
	}

	readHeldOut := func() []registryFixtureRow {
		raw, err := os.ReadFile(filepath.Join(fixtures, "registry_held_out.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var rows []registryFixtureRow
		gomega.Expect(json.Unmarshal(raw, &rows)).To(gomega.Succeed())
		return rows
	}

	// writeSeed writes the fixture's (name, content) files into dir.
	writeSeed := func(dir string, files [][]json.RawMessage) {
		for _, pair := range files {
			var name string
			gomega.Expect(json.Unmarshal(pair[0], &name)).To(gomega.Succeed())
			body := pair[1]
			if len(body) > 0 && body[0] == '"' {
				var text string
				gomega.Expect(json.Unmarshal(body, &text)).To(gomega.Succeed())
				body = []byte(text)
			}
			gomega.Expect(os.WriteFile(filepath.Join(dir, name), body, 0o644)).To(gomega.Succeed())
		}
	}

	replay := func(row registryFixtureRow) {
		switch row.Fn {
		case "candidate_session_ids":
			var in struct {
				Files [][]json.RawMessage `json:"files"`
				Now   float64             `json:"now"`
			}
			gomega.Expect(json.Unmarshal(row.Input, &in)).To(gomega.Succeed())
			dir := ginkgo.GinkgoT().TempDir()
			writeSeed(dir, in.Files)
			var want []string
			gomega.Expect(json.Unmarshal(row.Got, &want)).To(gomega.Succeed())
			gomega.Expect(CandidateSessionIDs(dir, in.Now)).To(gomega.Equal(want), row.Name)
		case "registry_entries":
			var in struct {
				Files     [][]json.RawMessage `json:"files"`
				SessionID string              `json:"session_id"`
			}
			gomega.Expect(json.Unmarshal(row.Input, &in)).To(gomega.Succeed())
			dir := ginkgo.GinkgoT().TempDir()
			writeSeed(dir, in.Files)
			got := make([]string, 0)
			for _, entry := range RegistryEntries(dir, in.SessionID) {
				got = append(got, filepath.Base(entry.Path))
			}
			var want []string
			gomega.Expect(json.Unmarshal(row.Got, &want)).To(gomega.Succeed())
			gomega.Expect(got).To(gomega.Equal(want), row.Name)
		case "resolve_transcript":
			var in struct {
				Cwd       string   `json:"cwd"`
				SessionID string   `json:"session_id"`
				Files     []string `json:"files"`
			}
			gomega.Expect(json.Unmarshal(row.Input, &in)).To(gomega.Succeed())
			dir := ginkgo.GinkgoT().TempDir()
			for _, rel := range in.Files {
				full := filepath.Join(dir, rel)
				gomega.Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(gomega.Succeed())
				gomega.Expect(os.WriteFile(full, []byte("{}"), 0o644)).To(gomega.Succeed())
			}
			got := ResolveTranscript(in.Cwd, in.SessionID, dir)
			relative := ""
			if got != "" {
				var err error
				relative, err = filepath.Rel(dir, got)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
			}
			if string(row.Got) == "null" {
				gomega.Expect(relative).To(gomega.BeEmpty(), row.Name)
				return
			}
			var want string
			gomega.Expect(json.Unmarshal(row.Got, &want)).To(gomega.Succeed())
			gomega.Expect(relative).To(gomega.Equal(want), row.Name)
		default:
			ginkgo.Fail("unknown fixture fn: " + row.Fn)
		}
	}

	ginkgo.It("matches the Python reference on every registry golden case", func() {
		rows := readGolden()
		gomega.Expect(rows).To(gomega.HaveLen(20))
		for _, row := range rows {
			replay(row)
		}
	})

	ginkgo.It("matches the held-out registry cases", func() {
		rows := readHeldOut()
		gomega.Expect(rows).To(gomega.HaveLen(5))
		for _, row := range rows {
			replay(row)
		}
	})
})

var _ = ginkgo.Describe("registry reader divergences", func() {
	ginkgo.It("skips a non-dict registry JSON file (Python raises AttributeError)", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(filepath.Join(dir, "a.json"),
			[]byte(`["not", "a", "dict"]`), 0o644)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "b.json"),
			[]byte(`{"sessionId": "s1", "pid": 1}`), 0o644)).To(gomega.Succeed())
		entries := RegistryEntries(dir, "s1")
		gomega.Expect(entries).To(gomega.HaveLen(1))
		gomega.Expect(filepath.Base(entries[0].Path)).To(gomega.Equal("b.json"))
	})
})
