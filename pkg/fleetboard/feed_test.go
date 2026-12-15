// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard_test

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

var _ = ginkgo.Describe("LoadEvents", func() {
	var dir string

	ginkgo.BeforeEach(func() {
		var err error
		dir, err = os.MkdirTemp("", "fleetboard-events")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "abc.events.jsonl"), []byte(
			`{"item_id":"i1","session_id":"s1","type":"open","kind":"permission","detail":"approve: x","event":"PermissionRequest","ts":10}
{"item_id":"i2","session_id":"s2","type":"open","kind":"question","detail":"q","event":"Stop","ts":20}
{"item_id":"i1","type":"close"}
`), 0o644)).To(gomega.Succeed())
	})

	ginkgo.AfterEach(func() { _ = os.RemoveAll(dir) })

	ginkgo.It("marks a closed item answered and leaves the other open", func() {
		got := fleetboard.LoadEvents(dir)
		bySession := map[string]fleetboard.FeedRecord{}
		for _, r := range got {
			bySession[r.SessionID] = r
		}
		gomega.Expect(bySession).To(gomega.HaveLen(2))
		gomega.Expect(bySession["s1"].State).To(gomega.Equal("answered"))
		gomega.Expect(bySession["s2"].State).To(gomega.Equal("open"))
		gomega.Expect(bySession["s2"].Event).To(gomega.Equal("Stop"))
	})
})

var _ = ginkgo.Describe("Load", func() {
	var dir string

	ginkgo.BeforeEach(func() {
		var err error
		dir, err = os.MkdirTemp("", "fleetboard-load")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "s2.needs.json"),
			[]byte(`{"session_id":"s2","kind":"question","detail":"q"}`), 0o644)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "s3.needs.json"),
			[]byte(`{"session_id":"s3","kind":"question","detail":"q"}`), 0o644)).To(gomega.Succeed())
	})

	ginkgo.AfterEach(func() { _ = os.RemoveAll(dir) })

	source := func() []fleetboard.FeedRecord {
		return []fleetboard.FeedRecord{{SessionID: "s1", Kind: "permission"}}
	}

	ginkgo.It("merges the store source with legacy snapshots", func() {
		got := fleetboard.Load("needs", dir, "", source)
		sids := map[string]bool{}
		for _, r := range got {
			sids[r.SessionID] = true
		}
		gomega.Expect(sids).To(gomega.HaveKey("s1"))
		gomega.Expect(sids).To(gomega.HaveKey("s2"))
		gomega.Expect(sids).To(gomega.HaveKey("s3"))
	})

	ginkgo.It("excludes this session's own records", func() {
		got := fleetboard.Load("needs", dir, "s1", source)
		for _, r := range got {
			gomega.Expect(r.SessionID).NotTo(gomega.Equal("s1"))
		}
	})

	ginkgo.It("drops a snapshot the store already covers", func() {
		covering := func() []fleetboard.FeedRecord {
			return []fleetboard.FeedRecord{{SessionID: "s2", Kind: "permission"}}
		}
		got := fleetboard.Load("needs", dir, "", covering)
		seen := 0
		for _, r := range got {
			if r.SessionID == "s2" {
				seen++
			}
		}
		gomega.Expect(seen).To(gomega.Equal(1), "the store row wins, the stale snapshot is dropped")
	})
})
