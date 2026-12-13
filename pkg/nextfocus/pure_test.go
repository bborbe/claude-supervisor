// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package nextfocus_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/nextfocus"
)

func TestNextFocus(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "next-focus-answer helpers")
}

var _ = ginkgo.Describe("the next-focus helpers", func() {
	ginkgo.It("matches the Python on the captured cases", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "pure.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			BlockNumber []struct {
				Lines []string `json:"lines"`
				Out   int      `json:"out"`
			} `json:"block_number"`
			KindOfKey []struct {
				Key string `json:"key"`
				Out string `json:"out"`
			} `json:"kind_of_key"`
			UnquotePayload []struct {
				In  *string `json:"in"`
				Out string  `json:"out"`
			} `json:"unquote_payload"`
			ConsumedPath []struct {
				Vault string `json:"vault"`
				Out   string `json:"out"`
			} `json:"consumed_path"`
			PickedItemNames []struct {
				Lines []string `json:"lines"`
				Out   []string `json:"out"`
			} `json:"picked_item_names"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.BeNil())
		gomega.Expect(fixture.BlockNumber).NotTo(gomega.BeEmpty())

		// ⚠️ A fixture whose every expectation is the same value passes against a port that
		// returns that constant. Assert the spread before trusting the loop.
		distinct := map[int]struct{}{}
		for _, c := range fixture.BlockNumber {
			distinct[c.Out] = struct{}{}
			gomega.Expect(nextfocus.BlockNumber(c.Lines)).To(gomega.Equal(c.Out), "block_number(%v)", c.Lines)
		}
		gomega.Expect(len(distinct)).To(gomega.BeNumerically(">", 1), "the block_number fixture must not be constant")

		for _, c := range fixture.KindOfKey {
			gomega.Expect(nextfocus.KindOfKey(c.Key)).To(gomega.Equal(c.Out), "kind_of_key(%q)", c.Key)
		}
		for _, c := range fixture.UnquotePayload {
			in := ""
			if c.In != nil {
				in = *c.In
			}
			gomega.Expect(nextfocus.UnquotePayload(in)).To(gomega.Equal(c.Out), "unquote_payload(%q)", in)
		}
		for _, c := range fixture.ConsumedPath {
			gomega.Expect(filepath.ToSlash(nextfocus.ConsumedPath("/tmp/c", c.Vault))).To(
				gomega.Equal(c.Out), "consumed_path(%q)", c.Vault,
			)
		}
		for _, c := range fixture.PickedItemNames {
			got := nextfocus.PickedItemNames(c.Lines)
			if len(c.Out) == 0 {
				gomega.Expect(got).To(gomega.BeEmpty(), "picked_item_names(%v)", c.Lines)
				continue
			}
			gomega.Expect(got).To(gomega.Equal(c.Out), "picked_item_names(%v)", c.Lines)
		}
	})

	ginkgo.It("reads a consumed log without discarding the entries around a bad line", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "v.jsonl")
		gomega.Expect(os.WriteFile(path, []byte(
			"{\"card_key\":\"k1\",\"item_id\":\"i1\"}\n\nnot json\n{\"card_key\":\"k2\",\"item_id\":\"i2\"}\n",
		), 0o644)).To(gomega.BeNil())

		entries, notes, err := nextfocus.LoadConsumed(path)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(entries).To(gomega.HaveLen(2))
		gomega.Expect(entries[0].CardKey).To(gomega.Equal("k1"))
		gomega.Expect(entries[1].ItemID).To(gomega.Equal("i2"))
		gomega.Expect(notes).To(gomega.HaveLen(1))
	})

	ginkgo.It("treats a missing consumed log as empty rather than an error", func() {
		entries, notes, err := nextfocus.LoadConsumed(filepath.Join(ginkgo.GinkgoT().TempDir(), "absent.jsonl"))
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(entries).To(gomega.BeEmpty())
		gomega.Expect(notes).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("the consume report", func() {
	ginkgo.It("renders every branch the Python did", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "pure.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			Render []struct {
				In struct {
					Consumed  []nextfocus.ConsumedEntryResult `json:"consumed"`
					Notes     []string                        `json:"notes"`
					OpenCards int                             `json:"open_cards"`
					Pending   int                             `json:"pending"`
				} `json:"in"`
				Out string `json:"out"`
			} `json:"render"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.BeNil())
		gomega.Expect(fixture.Render).NotTo(gomega.BeEmpty())
		for _, c := range fixture.Render {
			gomega.Expect(nextfocus.Render(c.In.Consumed, c.In.Notes, c.In.OpenCards, c.In.Pending)).To(
				gomega.Equal(c.Out), "render(%v)", c.In,
			)
		}
	})
})
