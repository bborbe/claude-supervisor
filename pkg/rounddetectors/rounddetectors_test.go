// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package rounddetectors

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func TestRoundDetectors(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "rounddetectors suite")
}

var _ = ginkgo.Describe("helpers", func() {
	ginkgo.It("reads both document shapes", func() {
		gomega.Expect(sessionsOf(map[string]any{"s": map[string]any{}})).To(gomega.HaveKey("s"))
		gomega.Expect(sessionsOf(map[string]any{"sessions": map[string]any{"s": map[string]any{}}})).To(gomega.HaveKey("s"))
		gomega.Expect(sessionsOf(map[string]any{"sessions": []any{}})).To(gomega.BeNil())
		gomega.Expect(sessionsOf([]any{})).To(gomega.BeNil())
	})
	ginkgo.It("titles, clips and waiting verbs match the Python", func() {
		gomega.Expect(taskTitle("/v/25 Tasks/Some Subject.md")).To(gomega.Equal("Some Subject"))
		gomega.Expect(taskTitle("")).To(gomega.BeEmpty())
		gomega.Expect(clip("  a\n b  ", 60)).To(gomega.Equal("a b"))
		gomega.Expect(clip("abcdef", 4)).To(gomega.Equal("abc…"))
		gomega.Expect(isWaitingAsk("👤 You: pick — 1. x")).To(gomega.BeTrue())
		gomega.Expect(isWaitingAsk("👤 You: &nbsp;approve: go")).To(gomega.BeTrue())
		gomega.Expect(isWaitingAsk("👤 You: nothing — done")).To(gomega.BeFalse())
	})
	ginkgo.It("refuses unknown flags and missing values", func() {
		var out, errOut bytes.Buffer
		exit := RunWithDeps(context.Background(), []string{"--nope"}, strings.NewReader("{}"), &out, &errOut, DefaultDeps())
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("round-detectors.py: error: unrecognized arguments: --nope"))
		out.Reset()
		errOut.Reset()
		exit = RunWithDeps(context.Background(), []string{"--document"}, strings.NewReader("{}"), &out, &errOut, DefaultDeps())
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("argument --document: expected one argument"))
	})
})
