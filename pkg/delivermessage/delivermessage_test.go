// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package delivermessage

import (
	"bytes"
	"context"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func TestDeliverMessage(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "delivermessage suite")
}

func cliDeps(live string, row map[string]any) (Deps, *map[string]any) {
	payload := map[string]any{}
	return Deps{
		Liveness:  func(context.Context, string) (string, string, bool) { return live, live + " — ok", true },
		RosterRow: func(context.Context, string) (map[string]any, string, bool) { return row, "", false },
		Post: func(_ context.Context, _ string, p map[string]any) (int, any, bool) {
			payload = p
			return 200, map[string]any{"ok": true}, false
		},
	}, &payload
}

func runCLI(deps Deps, argv ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	exit := RunWithDeps(context.Background(), argv, &stdout, &stderr, deps)
	return exit, stdout.String(), stderr.String()
}

var _ = ginkgo.Describe("CLI surface", func() {
	ginkgo.It("refuses unknown flags and bad flag combinations", func() {
		deps, _ := cliDeps("LIVE", map[string]any{"controls": []any{"message"}})
		exit, _, errOut := runCLI(deps, "--session-id", "s", "--text", "hi", "--nope")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(errOut).To(gomega.ContainSubstring("deliver-message.py: error: unrecognized arguments: --nope"))
		exit, _, errOut = runCLI(deps, "--session-id", "s", "--text", "hi", "--behavior", "allow")
		gomega.Expect(exit).To(gomega.Equal(1))
		gomega.Expect(errOut).To(gomega.ContainSubstring("--behavior and --message only apply with --answer"))
		exit, _, errOut = runCLI(deps, "--session-id", "s", "--text", "")
		gomega.Expect(exit).To(gomega.Equal(1))
		gomega.Expect(errOut).To(gomega.ContainSubstring("--text must not be empty"))
		exit, _, errOut = runCLI(deps, "--session-id", "s", "--answer", "r1")
		gomega.Expect(exit).To(gomega.Equal(1))
		gomega.Expect(errOut).To(gomega.ContainSubstring("--answer requires --behavior allow|deny"))
	})
	ginkgo.It("sends the answer payload with behavior and message", func() {
		deps, payload := cliDeps("LIVE", map[string]any{"controls": []any{"message"}})
		exit, out, _ := runCLI(deps, "--session-id", "s", "--answer", "r1", "--behavior", "deny", "--message", "no")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(*payload).To(gomega.HaveKeyWithValue("request_id", "r1"))
		gomega.Expect(*payload).To(gomega.HaveKeyWithValue("behavior", "deny"))
		gomega.Expect(*payload).To(gomega.HaveKeyWithValue("message", "no"))
		gomega.Expect(out).To(gomega.ContainSubstring(`"http_status": 200`))
	})
	ginkgo.It("prints help and quotes ids", func() {
		deps, _ := cliDeps("LIVE", nil)
		exit, out, _ := runCLI(deps, "--help")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.ContainSubstring("Reach — which sessions this script delivers to"))
		gomega.Expect(quote("a/b?c d")).To(gomega.Equal("a%2Fb%3Fc%20d"))
	})
	ginkgo.It("reads delivered before sent and rejects unverified", func() {
		block := func(text string) any { return map[string]any{"content": []any{map[string]any{"text": text}}} }
		gomega.Expect(mcpDeliveryVerdict(block(`{"sent": true, "delivered": false}`))).To(gomega.Equal("refused"))
		gomega.Expect(mcpDeliveryVerdict(block(`{"delivered": "unverified", "sent": true}`))).To(gomega.Equal("unknown"))
		gomega.Expect(mcpDeliveryVerdict(block(`{"delivered": "delivered"}`))).To(gomega.Equal("delivered"))
		gomega.Expect(mcpErrorUncertain("keystrokes reached the pty")).To(gomega.BeTrue())
		gomega.Expect(mcpErrorUncertain("agent refused")).To(gomega.BeFalse())
		gomega.Expect(submissionConfirmed("hello world\n❯", true, "hello world")).To(gomega.BeTrue())
		gomega.Expect(submissionConfirmed("hello world\n❯", false, "hello world")).To(gomega.BeFalse())
		gomega.Expect(submissionHead("  \n  first line  \nsecond")).To(gomega.Equal("first line"))
	})
})
