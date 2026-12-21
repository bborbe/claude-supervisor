// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/notifygate"
)

var _ = ginkgo.Describe("the hold store", func() {
	ginkgo.It("reads holds and treats every failure as nothing held", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "holds.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			ReadHolds []struct {
				Label string          `json:"label"`
				Body  json.RawMessage `json:"body"`
				Out   map[string]any  `json:"out"`
			} `json:"read_holds"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.Succeed())

		dir := ginkgo.GinkgoT().TempDir()
		for _, testCase := range fixture.ReadHolds {
			ginkgo.By("case " + testCase.Label)
			path := filepath.Join(dir, testCase.Label+".json")
			if string(testCase.Body) != "null" {
				body := string(testCase.Body)
				var text string
				if json.Unmarshal(testCase.Body, &text) == nil {
					body = text
				}
				gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
			}
			gomega.Expect(notifygate.ReadHolds(context.Background(), path)).To(gomega.Equal(testCase.Out))
		}
	})
})

var _ = ginkgo.Describe("the hold store path", func() {
	ginkgo.It("falls back to the pre-move store when the moved store does not exist", func() {
		home := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("HOME", home)
		ginkgo.GinkgoT().Setenv("XDG_STATE_HOME", "")
		ginkgo.GinkgoT().Setenv("SUPERVISOR_HOLDS", "")
		legacy := filepath.Join(home, ".claude", "state", "session-holds.json")
		gomega.Expect(os.MkdirAll(filepath.Dir(legacy), 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(legacy, []byte(`{"version":1,"holds":{}}`), 0o600)).To(gomega.Succeed())
		gomega.Expect(notifygate.HoldsPath()).To(gomega.Equal(legacy))
	})

	ginkgo.It("prefers the moved store when both exist", func() {
		home := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("HOME", home)
		ginkgo.GinkgoT().Setenv("XDG_STATE_HOME", "")
		ginkgo.GinkgoT().Setenv("SUPERVISOR_HOLDS", "")
		current := filepath.Join(home, ".local", "state", "claude-supervisor", "session-holds.json")
		legacy := filepath.Join(home, ".claude", "state", "session-holds.json")
		gomega.Expect(os.MkdirAll(filepath.Dir(current), 0o750)).To(gomega.Succeed())
		gomega.Expect(os.MkdirAll(filepath.Dir(legacy), 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(current, []byte(`{"version":1,"holds":{}}`), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(legacy, []byte(`{"version":1,"holds":{}}`), 0o600)).To(gomega.Succeed())
		gomega.Expect(notifygate.HoldsPath()).To(gomega.Equal(current))
	})
})
