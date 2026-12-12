// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// paneForGoldenDir holds the fixtures `pane_for` is proven against.
const paneForGoldenDir = "testdata/panefor"

// paneForCase is one row of testdata/panefor/golden.jsonl, answered by
// `scripts/who-needs-me.py`'s `pane_for_maps`.
//
// The golden is captured, never hand-written: regenerate it with the capture
// script named in testdata/panefor/README.md after any change to the reference.
type paneForCase struct {
	Name               string         `json:"name"`
	SessionID          string         `json:"session_id"`
	Records            []RecordedPane `json:"records"`
	PaneRead           string         `json:"pane_read"`
	WantPane           string         `json:"want_pane"`
	WantReason         string         `json:"want_reason"`
	Note               string         `json:"note"`
	RegistryUnreadable bool           `json:"registry_unreadable"`
}

// loadPaneForGolden reads the captured cases.
func loadPaneForGolden() []paneForCase {
	handle, err := os.Open(filepath.Join(paneForGoldenDir, "golden.jsonl"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	defer func() { _ = handle.Close() }()

	cases := make([]paneForCase, 0)
	scanner := bufio.NewScanner(handle)
	for scanner.Scan() {
		var one paneForCase
		gomega.Expect(json.Unmarshal(scanner.Bytes(), &one)).To(gomega.Succeed())
		cases = append(cases, one)
	}
	gomega.Expect(scanner.Err()).NotTo(gomega.HaveOccurred())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// paneForRegistryNames reads the fixture registry directory.
func paneForRegistryNames() (map[string]string, bool) {
	return ReadRegistryNames(filepath.Join(paneForGoldenDir, "registry"))
}

// paneForPanes reads the captured `wezterm cli list` listing.
func paneForPanes() (map[string]Pane, PaneReadFailure) {
	raw, err := os.ReadFile(filepath.Join(paneForGoldenDir, "panes.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return ParseWeztermListing(raw)
}

var _ = ginkgo.Describe("PaneForMaps", func() {
	ginkgo.It("answers every captured case exactly as who-needs-me.py does", func() {
		registry, registryOK := paneForRegistryNames()
		gomega.Expect(registryOK).To(gomega.BeTrue())
		gomega.Expect(registry).NotTo(gomega.BeEmpty())
		panes, listingFailure := paneForPanes()
		gomega.Expect(listingFailure).To(gomega.Equal(PaneReadOK))

		for _, one := range loadPaneForGolden() {
			cases, ok := registry, true
			if one.RegistryUnreadable {
				// An unreadable directory is the Python's `None`, which is a
				// different answer from an empty map.
				cases, ok = nil, false
			}
			pmap, failure := panes, PaneReadOK
			switch one.PaneRead {
			case "timeout":
				pmap, failure = nil, PaneReadTimeout
			case "unreadable":
				pmap, failure = nil, PaneReadUnreadable
			}
			pane, reason := PaneForMaps(one.SessionID, cases, ok, pmap, failure, one.Records)
			ginkgo.By(one.Name + " — " + one.Note)
			gomega.Expect(pane).To(gomega.Equal(one.WantPane), one.Name)
			gomega.Expect(reason).To(gomega.Equal(one.WantReason), one.Name)
		}
	})

	// The anti-laziness control. Every case above is satisfiable by a lookup table
	// keyed on the fixture session ids, so the answer is re-derived from MUTATED
	// inputs: the expected value comes from the mutation, not from the fixture, and
	// a table (or any hardcoded map) returns the old value and fails.
	ginkgo.It("tracks the pane listing rather than the fixture ids", func() {
		registry, registryOK := paneForRegistryNames()
		gomega.Expect(registryOK).To(gomega.BeTrue())

		mutated := paneForMutatedListing(ginkgo.GinkgoT().TempDir(), "7", "42", "◐ Sample Task")
		pane, reason := PaneForMaps("bbbbbbbb", registry, true, mutated, PaneReadOK, nil)
		gomega.Expect(reason).To(gomega.BeEmpty())
		gomega.Expect(pane).To(gomega.Equal("42"))
	})

	ginkgo.It("tracks a renamed session and a renamed pane title", func() {
		dir := ginkgo.GinkgoT().TempDir()
		registry, registryOK := paneForRegistryNames()
		gomega.Expect(registryOK).To(gomega.BeTrue())
		registry["bbbbbbbb-2222-4000-8000-000000000002"] = "Fresh Name"

		mutated := paneForMutatedListing(dir, "7", "55", "◐ Fresh Name")
		pane, reason := PaneForMaps("bbbbbbbb", registry, true, mutated, PaneReadOK, nil)
		gomega.Expect(reason).To(gomega.BeEmpty())
		gomega.Expect(pane).To(gomega.Equal("55"))
	})

	ginkgo.It("refuses a session whose pane title moved and whose records are gone", func() {
		registry, registryOK := paneForRegistryNames()
		gomega.Expect(registryOK).To(gomega.BeTrue())
		mutated := paneForMutatedListing(ginkgo.GinkgoT().TempDir(), "7", "42", "◐ Somewhere Else")
		pane, reason := PaneForMaps("bbbbbbbb", registry, true, mutated, PaneReadOK, nil)
		gomega.Expect(pane).To(gomega.BeEmpty())
		gomega.Expect(reason).To(gomega.ContainSubstring("no pane resolves"))
	})
})

// paneForMutatedListing rewrites the captured listing with one row's id and title
// replaced, and returns it parsed — the mutation the anti-laziness control reads.
func paneForMutatedListing(dir, fromID, toID, toTitle string) map[string]Pane {
	raw, err := os.ReadFile(filepath.Join(paneForGoldenDir, "panes.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())

	var rows []map[string]any
	gomega.Expect(json.Unmarshal(raw, &rows)).To(gomega.Succeed())
	found := false
	for _, row := range rows {
		if id, _ := row["pane_id"].(float64); int(id) != atoiOr(fromID) {
			continue
		}
		row["pane_id"] = atoiOr(toID)
		row["title"] = toTitle
		found = true
	}
	gomega.Expect(found).To(gomega.BeTrue(), "the listing must carry the row to mutate")

	rewritten, err := json.Marshal(rows)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	path := filepath.Join(dir, "panes.json")
	gomega.Expect(os.WriteFile(path, rewritten, 0o600)).To(gomega.Succeed())
	panes, failure := ParseWeztermListing(rewritten)
	gomega.Expect(failure).To(gomega.Equal(PaneReadOK))
	return panes
}

// atoiOr parses a small decimal, returning -1 for anything else.
func atoiOr(text string) int {
	value := 0
	if text == "" {
		return -1
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return -1
		}
		value = value*10 + int(r-'0')
	}
	return value
}

var _ = ginkgo.Describe("resolveJumpURL", func() {
	// A future change that reintroduces the interpreter is caught here rather than
	// by a grep: the runner records every argv the resolver spawns.
	ginkgo.It("spawns no interpreter — only jump-link.py", func() {
		runner := &paneForRecordingRunner{}
		resolver := &PaneResolver{
			RegistryDir: filepath.Join(paneForGoldenDir, "registry"),
			ListPanes: func(context.Context) (map[string]Pane, PaneReadFailure) {
				return paneForPanes()
			},
		}
		url := resolveJumpURL(context.Background(), runner, resolver, "bbbbbbbb")
		gomega.Expect(url).To(gomega.Equal("https://example.invalid/jump?pane=7"))
		gomega.Expect(runner.calls).To(gomega.HaveLen(1))
		gomega.Expect(runner.calls[0]).To(gomega.ContainSubstring("jump-link.py"))
		for _, call := range runner.calls {
			gomega.Expect(strings.Contains(call, "who-needs-me.py")).To(gomega.BeFalse())
			gomega.Expect(strings.HasPrefix(call, "python")).To(gomega.BeFalse())
		}
	})
})

// paneForRecordingRunner records every spawned argv and answers jump-link.py with
// a fixed URL.
type paneForRecordingRunner struct {
	calls []string
}

func (r *paneForRecordingRunner) Run(
	_ context.Context,
	name string,
	args ...string,
) ([]byte, int, error) {
	r.calls = append(r.calls, strings.Join(append([]string{name}, args...), " "))
	if strings.HasSuffix(name, "jump-link.py") {
		return []byte("https://example.invalid/jump?pane=" + strings.Join(args, " ")), 0, nil
	}
	return nil, 0, nil
}
