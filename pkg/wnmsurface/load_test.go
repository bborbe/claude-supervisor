// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package wnmsurface_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/wnmsurface"
)

var _ = ginkgo.Describe("Load", func() {
	ginkgo.It("materializes a distinct fixture tree per case", func() {
		names := caseDirs("load")
		gomega.Expect(names).NotTo(gomega.BeEmpty())
		seen := make(map[string]string, len(names))
		for _, name := range names {
			state := loadFixture(name)
			digest := treeDigest(state)
			other, duplicate := seen[digest]
			gomega.Expect(duplicate).To(gomega.BeFalse(),
				"case %s materializes the same fixture tree as %s", name, other)
			seen[digest] = name
		}
	})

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

			state := loadFixture(name)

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

// loadFixture copies the case's own fixture tree — `testdata/wnmsurface/load/<case>/state/`,
// written by capture.py — into a fresh temp state directory. Each case controls its
// own event-log/legacy-snapshot overlap; no shared fixture can exercise it.
func loadFixture(name string) string {
	src := filepath.Join(goldenRoot, "load", name, "state")
	entries, err := os.ReadDir(src)
	gomega.Expect(err).NotTo(gomega.HaveOccurred(), "case %s fixture state", name)
	gomega.Expect(entries).NotTo(gomega.BeEmpty(), "case %s fixture state", name)
	state := ginkgo.GinkgoT().TempDir()
	for _, entry := range entries {
		gomega.Expect(entry.IsDir()).To(gomega.BeFalse(), "case %s fixture state has a directory", name)
		body, err := os.ReadFile(filepath.Join(src, entry.Name()))
		gomega.Expect(err).NotTo(gomega.HaveOccurred(), "case %s fixture %s", name, entry.Name())
		gomega.Expect(os.WriteFile(filepath.Join(state, entry.Name()), body, 0o600)).To(gomega.Succeed())
	}
	return state
}

// treeDigest hashes the materialized state directory: sorted filenames and their
// contents. Two cases that materialize the same tree produce the same digest.
func treeDigest(state string) string {
	entries, err := os.ReadDir(state)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	hash := sha256.New()
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		body, err := os.ReadFile(filepath.Join(state, name))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		hash.Write([]byte(name))
		hash.Write([]byte{0})
		hash.Write(body)
		hash.Write([]byte{0})
	}
	return strings.ToLower(hex.EncodeToString(hash.Sum(nil)))
}
