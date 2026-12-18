// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

var _ = ginkgo.Describe("ParseLivenessRows", func() {
	ginkgo.It("parses the JSON body after a header line", func() {
		rows, ok := attentionaskpost.ParseLivenessRows(`rows=1 registry_live=1 degraded=0
[{"sessionId":"abc","alive":true}]`)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(rows).To(gomega.HaveLen(1))
	})

	ginkgo.It("returns false when there is no JSON array", func() {
		_, ok := attentionaskpost.ParseLivenessRows("no rows here")
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("returns false for invalid JSON", func() {
		_, ok := attentionaskpost.ParseLivenessRows("[not json")
		gomega.Expect(ok).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("SubjectLive", func() {
	rows := []map[string]any{
		{"sessionId": "abcdef1234", "alive": true},
		{"session_id": "zzz999", "alive": false},
	}

	ginkgo.It("returns true for a live matching prefix", func() {
		got := attentionaskpost.SubjectLive("abc", rows)
		gomega.Expect(got).NotTo(gomega.BeNil())
		gomega.Expect(*got).To(gomega.BeTrue())
	})

	ginkgo.It("matches the snake_case session_id field", func() {
		got := attentionaskpost.SubjectLive("ZZZ", rows)
		gomega.Expect(got).NotTo(gomega.BeNil())
		gomega.Expect(*got).To(gomega.BeFalse())
	})

	ginkgo.It("returns false when no row matches", func() {
		got := attentionaskpost.SubjectLive("nope", rows)
		gomega.Expect(got).NotTo(gomega.BeNil())
		gomega.Expect(*got).To(gomega.BeFalse())
	})

	ginkgo.It("returns nil for an unknown read", func() {
		gomega.Expect(attentionaskpost.SubjectLive("abc", nil)).To(gomega.BeNil())
		gomega.Expect(attentionaskpost.SubjectLive("", rows)).To(gomega.BeNil())
	})
})

var _ = ginkgo.Describe("ListPayload", func() {
	ginkgo.It("lists registry-live sessions and marks degraded ones", func() {
		identity := map[string]map[string]any{
			"s1": {"pid": 1, "name": "one", "alive": true},
			"s2": {"pid": 2, "name": "two", "alive": true},
			"s3": {"pid": 3, "alive": false},
		}
		live := []map[string]any{
			{"session_id": "s1", "source": "heartbeat", "state": "live", "age_seconds": 5},
			{"session_id": "s9", "source": "cluster"},
		}
		payload, registryLive, degraded := attentionaskpost.ListPayload(identity, live)
		gomega.Expect(registryLive).To(gomega.Equal(2))
		gomega.Expect(degraded).To(gomega.Equal(1))
		gomega.Expect(payload).To(gomega.HaveLen(3))
		byID := map[string]map[string]any{}
		for _, rec := range payload {
			byID[rec["sessionId"].(string)] = rec
		}
		gomega.Expect(byID["s1"]["degraded"]).To(gomega.BeFalse())
		gomega.Expect(byID["s2"]["degraded"]).To(gomega.BeTrue())
		gomega.Expect(byID["s2"]["source"]).To(gomega.Equal("none"))
		gomega.Expect(byID["s9"]["source"]).To(gomega.Equal("cluster"))
		gomega.Expect(byID["s9"]["pid"]).To(gomega.BeNil())
		gomega.Expect(byID["s1"]["formerNames"]).To(gomega.Equal([]any{}))
	})

	ginkgo.It("handles an empty identity and no live rows", func() {
		payload, registryLive, degraded := attentionaskpost.ListPayload(nil, nil)
		gomega.Expect(payload).To(gomega.BeEmpty())
		gomega.Expect(registryLive).To(gomega.Equal(0))
		gomega.Expect(degraded).To(gomega.Equal(0))
	})
})
