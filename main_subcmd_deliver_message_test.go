// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/delivermessage"
)

// Parity test for `deliver-message`, asserted against the fixture captured from the
// Python (`testdata/cmdhelpers/capture_batch39.py`) before deletion.

type deliverMessageCase struct {
	Name    string              `json:"name"`
	HeldOut bool                `json:"held_out"`
	Argv    []string            `json:"argv"`
	Live    []json.RawMessage   `json:"live"`
	Roster  []json.RawMessage   `json:"roster"`
	Post    []json.RawMessage   `json:"post"`
	MCP     [][]json.RawMessage `json:"mcp"`
	Pane    []string            `json:"pane"`
	Exit    int                 `json:"exit"`
	Stdout  string              `json:"stdout"`
	Stderr  string              `json:"stderr"`
}

func rawToAny(raw json.RawMessage) any       { var v any; _ = json.Unmarshal(raw, &v); return v }
func rawToString(raw json.RawMessage) string { var s string; _ = json.Unmarshal(raw, &s); return s }

var _ = ginkgo.Describe("deliver-message parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "deliver_message.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var cases []deliverMessageCase
		gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
		heldOut := 0
		for _, test := range cases {
			if test.HeldOut {
				heldOut++
				continue
			}
			mcp := make([]any, 0, len(test.MCP))
			for _, call := range test.MCP {
				mcp = append(mcp, []any{rawToAny(call[0]), rawToAny(call[1]), rawToAny(call[2])})
			}
			mcpIndex := 0
			deps := delivermessage.Deps{
				Liveness: func(context.Context, string) (string, string, bool) {
					verdict := rawToAny(test.Live[0])
					if verdict == nil {
						return "", rawToString(test.Live[1]), false
					}
					return verdict.(string), rawToString(test.Live[1]), true
				},
				RosterRow: func(context.Context, string) (map[string]any, string, bool) {
					if why := rawToAny(test.Roster[1]); why != nil {
						return nil, why.(string), true
					}
					if row := rawToAny(test.Roster[0]); row != nil {
						return row.(map[string]any), "", false
					}
					return nil, "", false
				},
				Post: func(context.Context, string, map[string]any) (int, any, bool) {
					code := 0
					if status := rawToAny(test.Post[0]); status != nil {
						code = int(status.(float64))
					}
					failed, _ := rawToAny(test.Post[2]).(bool)
					return code, rawToAny(test.Post[1]), failed
				},
				MCPCall: func(context.Context, string, map[string]any) (any, any, bool) {
					if mcpIndex >= len(mcp) {
						return nil, "unexpected mcp call", false
					}
					entry := mcp[mcpIndex].([]any)
					mcpIndex++
					unknown, _ := entry[2].(bool)
					return entry[0], entry[1], unknown
				},
				PaneFor:     func(string) (string, string) { return test.Pane[0], test.Pane[1] },
				PaneDeliver: func(string, string) (string, string) { return test.Pane[2], test.Pane[3] },
			}
			var stdout, stderr bytes.Buffer
			exit := delivermessage.RunWithDeps(context.Background(), test.Argv, &stdout, &stderr, deps)
			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gomega.Expect(stdout.String()).To(gomega.Equal(test.Stdout), test.Name+": stdout")
			gomega.Expect(stderr.String()).To(gomega.Equal(test.Stderr), test.Name+": stderr")
		}
		gomega.Expect(heldOut).To(gomega.Equal(1), "exactly one held-out case")
	})
	ginkgo.It("registers the helper", func() { gomega.Expect(subcommandNames()).To(gomega.ContainElement("deliver-message")) })
})
