// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package mcpversiongap_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/mcpversiongap"
)

func TestMcpVersionGap(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "mcp-version-gap helpers")
}

var _ = ginkgo.Describe("the version helpers", func() {
	ginkgo.It("matches the Python on the captured cases", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "pure.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			ModuleRepo []struct {
				In  string  `json:"in"`
				Out *string `json:"out"`
			} `json:"module_repo"`
			Semver []struct {
				In  string `json:"in"`
				Out []int  `json:"out"`
			} `json:"semver"`
			ClassifyVersion []struct {
				In  string `json:"in"`
				Out []any  `json:"out"`
			} `json:"classify_version"`
			ParseReleases []struct {
				In  string   `json:"in"`
				Out []string `json:"out"`
			} `json:"parse_releases"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.BeNil())
		gomega.Expect(fixture.ModuleRepo).NotTo(gomega.BeEmpty())

		for _, c := range fixture.ModuleRepo {
			got := mcpversiongap.ModuleRepo(c.In)
			if c.Out == nil {
				gomega.Expect(got).To(gomega.BeEmpty(), "module_repo(%q)", c.In)
				continue
			}
			gomega.Expect(got).To(gomega.Equal(*c.Out), "module_repo(%q)", c.In)
		}
		for _, c := range fixture.Semver {
			got := mcpversiongap.Semver(c.In)
			if c.Out == nil {
				gomega.Expect(got).To(gomega.BeNil(), "semver(%q)", c.In)
				continue
			}
			gomega.Expect(got).To(gomega.Equal(c.Out), "semver(%q)", c.In)
		}
		for _, c := range fixture.ClassifyVersion {
			kind, base := mcpversiongap.ClassifyVersion(c.In)
			wantKind, _ := c.Out[0].(string)
			wantBase := ""
			if c.Out[1] != nil {
				wantBase, _ = c.Out[1].(string)
			}
			gomega.Expect(kind).To(gomega.Equal(wantKind), "classify(%q)", c.In)
			gomega.Expect(base).To(gomega.Equal(wantBase), "classify(%q)", c.In)
		}
		for _, c := range fixture.ParseReleases {
			got := mcpversiongap.ParseReleases(c.In)
			if len(c.Out) == 0 {
				gomega.Expect(got).To(gomega.BeEmpty(), "parse_releases(%q)", c.In)
				continue
			}
			gomega.Expect(got).To(gomega.Equal(c.Out), "parse_releases(%q)", c.In)
		}
	})

	ginkgo.It("never calls a pre-release a release", func() {
		kind, base := mcpversiongap.ClassifyVersion("v1.2.3-rc1")
		gomega.Expect(kind).To(gomega.Equal("pseudo"),
			"a pre-release is not a shipped version, and counting one would report a gap as closed")
		gomega.Expect(base).To(gomega.Equal("v1.2.3"))
	})

	ginkgo.It("accepts both the JSON and the plain gh output", func() {
		gomega.Expect(mcpversiongap.ParseReleases(`[{"tagName":"v1.2.0"}]`)).To(
			gomega.Equal([]string{"v1.2.0"}))
		gomega.Expect(mcpversiongap.ParseReleases("v1.2.0\tLatest\tv1.2.0\t2026-11-20T09:05:57Z\n")).To(
			gomega.Equal([]string{"v1.2.0"}))
	})
})
