// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package wnmsurface_test

import (
	"context"
	"os"
	"path/filepath"
	"sort"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/wnmsurface"
)

var _ = ginkgo.Describe("Load", func() {
	ginkgo.It("matches every captured case", func() {
		names := caseDirs("load")
		gomega.Expect(names).NotTo(gomega.BeEmpty())
		for _, name := range names {
			var input struct {
				Suffix string `json:"suffix"`
				Me     string `json:"me"`
			}
			readJSON(filepath.Join(goldenRoot, "load", name, "input.json"), &input)
			var want []struct {
				SessionID string `json:"session_id"`
				Kind      string `json:"kind"`
				Detail    string `json:"detail"`
				State     string `json:"state"`
				Replayed  bool   `json:"replayed"`
			}
			readJSON(filepath.Join(goldenRoot, "load", name, "golden.json"), &want)

			state := ginkgo.GinkgoT().TempDir()
			writeFixture(state)

			events, err := wnmsurface.LoadEvents(context.Background(), state)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			got, err := wnmsurface.Load(context.Background(), input.Suffix, input.Me, events, state)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			gotIDs := make([]string, 0, len(got))
			for _, rec := range got {
				gotIDs = append(gotIDs, rec.SessionID)
			}
			wantIDs := make([]string, 0, len(want))
			for _, rec := range want {
				wantIDs = append(wantIDs, rec.SessionID)
			}
			sort.Strings(gotIDs)
			sort.Strings(wantIDs)
			gomega.Expect(gotIDs).To(gomega.Equal(wantIDs), "case %s ids", name)

			byID := make(map[string]wnmsurface.Record, len(got))
			for _, rec := range got {
				byID[rec.SessionID] = rec
			}
			for _, expected := range want {
				rec := byID[expected.SessionID]
				gomega.Expect(rec.Kind).To(gomega.Equal(expected.Kind), "case %s kind", name)
				gomega.Expect(rec.Detail).To(gomega.Equal(expected.Detail), "case %s detail", name)
				gomega.Expect(rec.State).To(gomega.Equal(expected.State), "case %s state", name)
				gomega.Expect(rec.Replayed).To(gomega.Equal(expected.Replayed), "case %s replayed", name)
			}
		}
	})
})

// writeFixture rebuilds the state tree capture.py used: one event-log session, one
// legacy needs snapshot, one tool snapshot.
func writeFixture(state string) {
	write := func(name, body string) {
		gomega.Expect(os.WriteFile(filepath.Join(state, name), []byte(body), 0o600)).To(gomega.Succeed())
	}
	write("s1.events.jsonl", `{"type":"open","item_id":"i1","session_id":"s1","kind":"question","detail":"approve: x"}`+"\n")
	write("s2.needs.json", `{"session_id":"s2","kind":"permission","detail":"approve: y"}`)
	write("s3.tool.json", `{"session_id":"s3","kind":"question","detail":"approve: z"}`)
}
