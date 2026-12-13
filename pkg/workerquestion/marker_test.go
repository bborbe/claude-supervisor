// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package workerquestion_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/workerquestion"
)

var _ = ginkgo.Describe("the answer marker", func() {
	ginkgo.It("classifies arms and markers the way the Python did", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "marker.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			IsOperatorArm []struct {
				Arm *string `json:"arm"`
				Out bool    `json:"out"`
			} `json:"is_operator_arm"`
			AnswererKindOf []struct {
				Arm *string `json:"arm"`
				Out string  `json:"out"`
			} `json:"answerer_kind_of"`
			MarkerFresh []struct {
				In  map[string]any `json:"in"`
				Out bool           `json:"out"`
			} `json:"marker_fresh"`
			MarkerFreshNow float64 `json:"marker_fresh_now"`
			CardExpiry     struct {
				TTL    float64 `json:"ttl"`
				Suffix string  `json:"suffix"`
				HasTZ  bool    `json:"has_tz"`
			} `json:"card_expiry"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.BeNil())
		gomega.Expect(fixture.IsOperatorArm).NotTo(gomega.BeEmpty())
		gomega.Expect(fixture.MarkerFresh).NotTo(gomega.BeEmpty())

		for _, c := range fixture.IsOperatorArm {
			arm := ""
			if c.Arm != nil {
				arm = *c.Arm
			}
			gomega.Expect(workerquestion.IsOperatorArm(arm)).To(gomega.Equal(c.Out), "is_operator_arm(%q)", arm)
		}
		for _, c := range fixture.AnswererKindOf {
			arm := ""
			if c.Arm != nil {
				arm = *c.Arm
			}
			gomega.Expect(workerquestion.AnswererKindOf(arm)).To(gomega.Equal(c.Out), "answerer_kind_of(%q)", arm)
		}
		// ⚠️ **The clock is pinned, not read.** The first capture used the real clock, so the
		// `ts: now` case read `true` at capture time and `false` an hour later — a fixture that
		// decays is not a fixture. `marker_fresh_now` is the instant the Python was told it was.
		now := time.Unix(int64(fixture.MarkerFreshNow), 0).UTC()
		gomega.Expect(now.IsZero()).To(gomega.BeFalse(), "marker_fresh_now must be recorded")
		for _, c := range fixture.MarkerFresh {
			gomega.Expect(workerquestion.MarkerFresh(c.In, now)).To(gomega.Equal(c.Out), "marker_fresh(%v)", c.In)
		}

		expiry := workerquestion.CardExpiry(time.Duration(fixture.CardExpiry.TTL)*time.Second, now)
		gomega.Expect(strings.HasSuffix(expiry, fixture.CardExpiry.Suffix)).To(
			gomega.BeTrue(), "card_expiry(%q) must end %q", expiry, fixture.CardExpiry.Suffix,
		)
		if fixture.CardExpiry.HasTZ {
			gomega.Expect(strings.HasSuffix(expiry, "Z")).To(gomega.BeFalse(), "Python isoformat writes +00:00, not Z")
		}
	})

	ginkgo.It("never counts an unknown arm as a manager", func() {
		gomega.Expect(workerquestion.AnswererKindOf("some-unknown-arm")).To(gomega.Equal("other"))
		gomega.Expect(workerquestion.AnswererKindOf(workerquestion.GateAnswererArm)).To(gomega.Equal("manager"))
	})
})
