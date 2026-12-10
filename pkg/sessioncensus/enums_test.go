// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// enumCase is one row of the axis table: an input, the exact claude_sessions
// label it must produce, and any additional lines it must also produce.
type enumCase struct {
	input Input
	label string
	extra []string
}

var _ = ginkgo.Describe("enum: each axis resolves to its closed enum", func() {
	ctx := context.Background()
	cases := []enumCase{
		{
			input: Input{Name: RootManagerName, Entrypoint: "cli"},
			label: `kind="manager",mode="interactive",role="manager",task_mode="unknown"`,
		},
		{
			input: Input{Entrypoint: "sdk-cli"},
			label: `kind="worker",mode="headless",role="unknown",task_mode="unknown"`,
		},
		{
			input: Input{},
			label: `kind="worker",mode="headless",role="unknown",task_mode="unknown"`,
			extra: []string{
				`claude_session_census_defaulted_sessions{axis="mode"} 1`,
				`claude_session_census_defaulted_sessions{axis="kind"} 1`,
			},
		},
		{
			input: Input{Entrypoint: "tmux"},
			label: `kind="worker",mode="invalid",role="unknown",task_mode="unknown"`,
			extra: []string{
				`claude_session_census_invalid_sessions{reason="entrypoint"} 1`,
			},
		},
		{
			input: Input{
				Entrypoint: "sdk-cli",
				Anchor:     &Anchor{PageType: "task", Role: RoleAgent, Mode: "headless"},
			},
			label: `kind="worker",mode="headless",role="agent",task_mode="headless"`,
		},
		{
			input: Input{
				Entrypoint: "cli",
				Anchor:     &Anchor{PageType: "task", Role: RoleAgent, Mode: "headless"},
			},
			label: `kind="worker",mode="interactive",role="agent",task_mode="headless"`,
		},
		{
			input: Input{
				Entrypoint: "sdk-cli",
				Anchor:     &Anchor{PageType: "task", Role: "operator"},
			},
			label: `kind="worker",mode="headless",role="unknown",task_mode="unknown"`,
		},
		{
			input: Input{
				Entrypoint: "sdk-cli",
				Anchor:     &Anchor{PageType: "task", Role: RoleAgent, Mode: "non_interactive"},
			},
			label: `kind="worker",mode="headless",role="agent",task_mode="headless"`,
		},
		{
			input: Input{
				Entrypoint: "sdk-cli",
				Anchor:     &Anchor{PageType: "goal"},
			},
			label: `kind="invalid",mode="headless",role="manager",task_mode="unknown"`,
			extra: []string{
				`claude_session_census_invalid_sessions{reason="manager_headless"} 1`,
			},
		},
	}
	for _, testCase := range cases {
		testCase := testCase
		ginkgo.It(testCase.label, func() {
			session := Classify(testCase.input, nil)
			text, err := Render(ctx, Census{Sessions: []Session{session}})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(strings.Count(text, testCase.label)).To(gomega.Equal(1))
			for _, expected := range testCase.extra {
				gomega.Expect(text).To(gomega.ContainSubstring(expected))
			}
		})
	}

	ginkgo.It("refuses to render a label outside the enum", func() {
		census := Census{Sessions: []Session{{
			SessionID: "session-1",
			Kind:      "robot",
			Mode:      ModeHeadless,
			Role:      RoleUnknown,
			TaskMode:  TaskModeUnknown,
		}}}
		text, err := Render(ctx, census)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("robot"))
		gomega.Expect(text).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("quantile: nearest-rank positions", func() {
	ginkgo.It("quantiles are nearest-rank", func() {
		value, ok := Quantile([]float64{1, 2, 3, 4, 5}, 0.5)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(value).To(gomega.Equal(3.0))
		value, ok = Quantile([]float64{1, 2, 3, 4, 5}, 0.9)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(value).To(gomega.Equal(5.0))
		value, ok = Quantile([]float64{7}, 0.5)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(value).To(gomega.Equal(7.0))
		value, ok = Quantile([]float64{7}, 0.9)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(value).To(gomega.Equal(7.0))
		_, ok = Quantile([]float64{}, 0.5)
		gomega.Expect(ok).To(gomega.BeFalse())
	})
})
