// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// answerTierTestScript is the probe path the fixtures wire. It matches no real
// file: the runner is a fake, and a real path would invite a spec that silently
// depends on the operator's marketplace clone.
const answerTierTestScript = "/scripts/answer-tier.py"

var _ = ginkgo.Describe("answer-tier resolver", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.Describe("ExecAnswerTierResolver.Resolve", func() {
		ginkgo.It("returns the probe's verdict", func() {
			scripts := &fakeScriptRunner{results: map[string]ScriptResult{
				answerTierTestScript: {
					ExitCode: 1,
					Stdout: `{"allowed":false,"expected":"m1","tier":"goal",` +
						`"answerer":"spawner","reason":"the goal manager owns it"}`,
				},
			}}
			out, failure := ExecAnswerTierResolver{
				Scripts: scripts, Script: answerTierTestScript,
			}.Resolve(ctx, "w1", "spawner")
			gomega.Expect(failure).To(gomega.BeEmpty())
			gomega.Expect(out.Expected).To(gomega.Equal("m1"))
			gomega.Expect(out.Tier).To(gomega.Equal("goal"))
			gomega.Expect(out.Mismatch()).To(gomega.BeTrue())
		})

		ginkgo.It("passes the worker and answerer as flags", func() {
			scripts := &fakeScriptRunner{results: map[string]ScriptResult{
				answerTierTestScript: {Stdout: `{"allowed":true}`},
			}}
			_, _ = ExecAnswerTierResolver{
				Scripts: scripts, Script: answerTierTestScript,
			}.Resolve(ctx, "w1", "m1")
			gomega.Expect(scripts.calls).To(gomega.HaveLen(1))
			gomega.Expect(scripts.calls[0]).To(gomega.Equal([]string{
				"python3", answerTierTestScript, "--worker", "w1", "--answerer", "m1",
			}))
		})

		ginkgo.It("reports an unwired runner as a read failure", func() {
			_, failure := ExecAnswerTierResolver{Script: answerTierTestScript}.Resolve(ctx, "w1", "m1")
			gomega.Expect(failure).To(gomega.ContainSubstring("not wired"))
		})

		ginkgo.It("reports an unconfigured script as a read failure", func() {
			_, failure := ExecAnswerTierResolver{Scripts: &fakeScriptRunner{}}.Resolve(ctx, "w1", "m1")
			gomega.Expect(failure).To(gomega.ContainSubstring("not configured"))
		})

		ginkgo.It("reports a runner error as a read failure", func() {
			scripts := &fakeScriptRunner{errs: map[string]error{
				answerTierTestScript: stderrors.New("boom"),
			}}
			_, failure := ExecAnswerTierResolver{
				Scripts: scripts, Script: answerTierTestScript,
			}.Resolve(ctx, "w1", "m1")
			gomega.Expect(failure).To(gomega.ContainSubstring("could not run"))
		})

		ginkgo.It("reports unparseable output as a read failure", func() {
			scripts := &fakeScriptRunner{results: map[string]ScriptResult{
				answerTierTestScript: {Stdout: "not json"},
			}}
			_, failure := ExecAnswerTierResolver{
				Scripts: scripts, Script: answerTierTestScript,
			}.Resolve(ctx, "w1", "m1")
			gomega.Expect(failure).To(gomega.ContainSubstring("unparseable"))
		})
	})

	ginkgo.Describe("AnswerTier.Mismatch", func() {
		ginkgo.It("is false when the answerer is the expected tier", func() {
			gomega.Expect(AnswerTier{Allowed: true, Expected: "m1", Tier: "goal"}.Mismatch()).
				To(gomega.BeFalse())
		})

		ginkgo.It("is true when a resolved tier differs from the answerer", func() {
			gomega.Expect(AnswerTier{Allowed: false, Expected: "m1", Tier: "goal"}.Mismatch()).
				To(gomega.BeTrue())
		})

		ginkgo.It("is false on cannot-tell, which is never a refusal", func() {
			gomega.Expect(AnswerTier{
				Allowed: false, Expected: "", Tier: AnswerTierCannotTell,
			}.Mismatch()).To(gomega.BeFalse())
		})
	})

	ginkgo.Describe("RosterToolServer.answerTier", func() {
		ginkgo.It("prefers the injected resolver over the script", func() {
			scripts := &fakeScriptRunner{results: map[string]ScriptResult{}}
			server := &RosterToolServer{
				Scripts:          scripts,
				AnswerTierScript: answerTierTestScript,
				AnswerTier: fakeAnswerTier{tier: AnswerTier{
					Allowed: true, Expected: "m1", Tier: "goal", Answerer: "m1",
				}},
			}

			out, failure := server.answerTier(ctx, "w1", "m1")

			gomega.Expect(failure).To(gomega.BeEmpty())
			gomega.Expect(out.Expected).To(gomega.Equal("m1"))
			gomega.Expect(out.Tier).To(gomega.Equal("goal"))
			gomega.Expect(scripts.calls).To(gomega.BeEmpty())
		})

		ginkgo.It("falls back to the script when no resolver is injected", func() {
			scripts := &fakeScriptRunner{results: map[string]ScriptResult{
				answerTierTestScript: {
					Stdout: `{"allowed":true,"expected":"m1","tier":"goal"}`,
				},
			}}
			server := &RosterToolServer{
				Scripts:          scripts,
				AnswerTierScript: answerTierTestScript,
			}

			out, failure := server.answerTier(ctx, "w1", "m1")

			gomega.Expect(failure).To(gomega.BeEmpty())
			gomega.Expect(out.Expected).To(gomega.Equal("m1"))
			gomega.Expect(scripts.calls).To(gomega.HaveLen(1))
		})

		ginkgo.It("reports an unconfigured probe when neither resolver nor script is set", func() {
			out, failure := (&RosterToolServer{}).answerTier(ctx, "w1", "m1")

			gomega.Expect(out).To(gomega.Equal(AnswerTier{}))
			gomega.Expect(failure).To(gomega.ContainSubstring("not configured"))
		})
	})
})
