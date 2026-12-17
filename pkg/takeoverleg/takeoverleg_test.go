// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package takeoverleg_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/takeoverleg"
)

func TestTakeoverLeg(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "takeoverleg suite")
}

func owner(session, loop string) *pkg.Ownership {
	return &pkg.Ownership{
		Verdict: pkg.OwnershipOwner,
		Reason:  "live-armed",
		Session: session,
		Loop:    loop,
	}
}

func cannotTell(session, loop string) *pkg.Ownership {
	return &pkg.Ownership{
		Verdict: pkg.OwnershipCannotTell,
		Reason:  "session UNKNOWN",
		Session: session,
		Loop:    loop,
	}
}

var _ = ginkgo.Describe("Decide", func() {
	ginkgo.DescribeTable("the takeover contract",
		func(asking, action, keeper string, own *pkg.Ownership, decision, reason string) {
			gotDecision, gotReason := takeoverleg.Decide(asking, action, keeper, own)
			gomega.Expect(gotDecision).To(gomega.Equal(decision))
			gomega.Expect(gotReason).To(gomega.Equal(reason))
		},
		ginkgo.Entry("a lower keeper holds the nudge", "topic", "nudge", "goal",
			owner("LIVE", "OK"), "hold", "owned by the goal manager"),
		ginkgo.Entry("the keeper acts on its own row", "topic", "nudge", "topic",
			owner("LIVE", "OK"), "act", "this tier is the keeper (topic)"),
		ginkgo.Entry("a goal tier reports a topic-kept row", "goal", "reap", "topic",
			owner("LIVE", "OK"), "report", "the topic tier owns it"),
		ginkgo.Entry("a fleet tier holds a topic-kept row", "fleet", "nudge", "topic",
			owner("LIVE", "OK"), "hold", "owned by the topic manager"),
		ginkgo.Entry("open is never authorised", "topic", "open", "topic",
			owner("LIVE", "OK"), "waiting",
			"the takeover gate never opens a worker; opening is /supervisor:open's question"),
		ginkgo.Entry("open from the goal tier is still waiting", "goal", "open", "goal",
			owner("LIVE", "OK"), "waiting",
			"the takeover gate never opens a worker; opening is /supervisor:open's question"),
		ginkgo.Entry("a fleet keeper is acted on by the fleet tier", "fleet", "nudge", "fleet",
			nil, "act", "this tier is the keeper (fleet)"),
		ginkgo.Entry("a fleet keeper is reported by the topic tier", "topic", "nudge", "fleet",
			nil, "report", "the fleet tier owns it"),
		ginkgo.Entry("a fleet keeper is reported by the goal tier", "goal", "nudge", "fleet",
			nil, "report", "the fleet tier owns it"),
		ginkgo.Entry("a fleet tier holds a goal-kept row", "fleet", "nudge", "goal",
			owner("LIVE", "OK"), "hold", "owned by the goal manager"),
		ginkgo.Entry("cannot-tell holds even for open", "topic", "open", "topic",
			cannotTell("UNKNOWN", "UNKNOWN"), "hold",
			"cannot-tell (session UNKNOWN, loop UNKNOWN)"),
		ginkgo.Entry("cannot-tell outranks the keeper match", "topic", "nudge", "topic",
			cannotTell("UNKNOWN", "UNKNOWN"), "hold",
			"cannot-tell (session UNKNOWN, loop UNKNOWN)"),
	)
})

func runCLI(
	resolver takeoverleg.Resolver,
	argv ...string,
) (int, string, string) {
	var stdout, stderr bytes.Buffer
	exit := takeoverleg.RunWithResolver(
		context.Background(), resolver, argv, &stdout, &stderr,
	)
	return exit, stdout.String(), stderr.String()
}

func fleetResolver() takeoverleg.Resolver {
	return func(
		_ context.Context, _ string, _, _ []string, _, _ string,
	) (string, *pkg.Ownership, []pkg.FellThrough) {
		return takeoverleg.TierFleet, nil, nil
	}
}

var _ = ginkgo.Describe("CLI surface", func() {
	ginkgo.It("parses --name=value and repeatable flags", func() {
		dir := ginkgo.GinkgoT().TempDir()
		var gotVault, gotDir, gotTopics string
		var gotGoals, gotTopicsList []string
		resolver := func(
			_ context.Context, vault string, goals, taskTopics []string,
			directory, topicsDir string,
		) (string, *pkg.Ownership, []pkg.FellThrough) {
			gotVault = vault
			gotDir, gotTopics = directory, topicsDir
			gotGoals, gotTopicsList = goals, taskTopics
			return takeoverleg.TierTopic, owner("LIVE", "OK"), nil
		}
		exit, out, errOut := runCLI(resolver,
			"--vault="+dir, "--tier=goal", "--action=open",
			"--goal", "Goal A", "--goal=Goal B",
			"--task-topic", "Topic A", "--dir", "/d", "--topics-dir=/t",
		)
		gomega.Expect(exit).To(gomega.Equal(0), errOut)
		gomega.Expect(gotVault).To(gomega.Equal(dir))
		gomega.Expect(gotGoals).To(gomega.Equal([]string{"Goal A", "Goal B"}))
		gomega.Expect(gotTopicsList).To(gomega.Equal([]string{"Topic A"}))
		gomega.Expect(gotDir).To(gomega.Equal("/d"))
		gomega.Expect(gotTopics).To(gomega.Equal("/t"))
		gomega.Expect(out).To(gomega.Equal(
			"waiting\ttopic\tthe takeover gate never opens a worker; " +
				"opening is /supervisor:open's question\n"))
	})

	ginkgo.It("uses the topic and nudge defaults", func() {
		dir := ginkgo.GinkgoT().TempDir()
		resolver := func(
			_ context.Context, _ string, _, _ []string, _, _ string,
		) (string, *pkg.Ownership, []pkg.FellThrough) {
			return takeoverleg.TierTopic, owner("LIVE", "OK"), nil
		}
		exit, out, _ := runCLI(resolver, "--vault", dir, "--goal", "A Goal")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.Equal("act\ttopic\tthis tier is the keeper (topic)\n"))
	})

	ginkgo.It("refuses a missing --vault", func() {
		exit, out, _ := runCLI(fleetResolver(), "--goal", "A Goal")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(out).To(gomega.Equal("hold\t\tmissing --vault\n"))
	})

	ginkgo.It("refuses a vault path that is not a directory", func() {
		exit, out, _ := runCLI(
			fleetResolver(), "--vault", "/tmp/does-not-exist-takeover-leg", "--goal", "A Goal",
		)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(out).To(gomega.Equal(
			"hold\t\tvault not found: /tmp/does-not-exist-takeover-leg\n"))
	})

	ginkgo.It("refuses a missing subject", func() {
		dir := ginkgo.GinkgoT().TempDir()
		exit, out, _ := runCLI(fleetResolver(), "--vault", dir)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(out).To(gomega.Equal("hold\t\tno subject (--goal or --task-topic)\n"))
	})

	ginkgo.It("refuses an invalid --tier choice", func() {
		exit, out, errOut := runCLI(fleetResolver(), "--tier", "nope")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(out).To(gomega.BeEmpty())
		gomega.Expect(errOut).To(gomega.ContainSubstring(
			"takeover-leg.py: error: argument --tier: invalid choice: 'nope' " +
				"(choose from 'goal', 'topic', 'fleet')"))
	})

	ginkgo.It("refuses an invalid --action choice", func() {
		exit, _, errOut := runCLI(fleetResolver(), "--action", "dance")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(errOut).To(gomega.ContainSubstring(
			"takeover-leg.py: error: argument --action: invalid choice: 'dance' " +
				"(choose from 'nudge', 'reap', 'open')"))
	})

	ginkgo.It("refuses an unknown flag", func() {
		exit, _, errOut := runCLI(fleetResolver(), "--nope")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(errOut).To(gomega.ContainSubstring(
			"takeover-leg.py: error: unrecognized arguments: --nope"))
	})

	ginkgo.It("refuses an option missing its value", func() {
		exit, _, errOut := runCLI(fleetResolver(), "--vault")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(errOut).To(gomega.ContainSubstring(
			"takeover-leg.py: error: argument --vault: expected one argument"))
	})

	ginkgo.It("prints help and exits 0", func() {
		exit, out, errOut := runCLI(fleetResolver(), "--help")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(errOut).To(gomega.BeEmpty())
		gomega.Expect(out).To(gomega.ContainSubstring(
			"May this tier act on a row? The takeover gate."))
	})

	ginkgo.It("accepts an unambiguous long-option prefix", func() {
		dir := ginkgo.GinkgoT().TempDir()
		resolver := func(
			_ context.Context, _ string, _, _ []string, _, _ string,
		) (string, *pkg.Ownership, []pkg.FellThrough) {
			return takeoverleg.TierFleet, nil, nil
		}
		exit, out, _ := runCLI(resolver, "--va", dir, "--go", "A Goal", "--ti", "fleet")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.Equal("act\tfleet\tthis tier is the keeper (fleet)\n"))
	})

	ginkgo.It("refuses an ambiguous long-option prefix", func() {
		exit, _, errOut := runCLI(fleetResolver(), "--t", "goal")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(errOut).To(gomega.ContainSubstring("takeover-leg.py: error: ambiguous option: --t"))
	})
})
