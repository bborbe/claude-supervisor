// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

// fixturePath is the 22-case capture taken from scripts/restart-precheck.py
// before it is ported.
const fixturePath = "../../testdata/restartprecheck/fixtures.json"

// loadFixtures reads the capture as group → cases.
func loadFixtures() map[string][]map[string]any {
	body, err := os.ReadFile(fixturePath)
	gomega.Expect(err).NotTo(gomega.HaveOccurred(), "fixture %s", fixturePath)
	var out map[string][]map[string]any
	gomega.Expect(json.Unmarshal(body, &out)).To(gomega.Succeed())
	return out
}

// fixtureGetter answers from a case's `payloads`. A path the case does not carry
// is the script's 404 — (nil, nil), not an error — because the absent case is a
// real answer and must not read as an unreadable store.
func fixtureGetter(payloads map[string]any) StoreGetter {
	return func(path string) (any, error) {
		if payloads == nil {
			return nil, nil
		}
		return payloads[path], nil
	}
}

// itemIDFromPayloads is the one full store id a case's payloads name.
func itemIDFromPayloads(payloads map[string]any) string {
	for path := range payloads {
		if strings.HasSuffix(path, "/attempt") {
			continue
		}
		return strings.TrimPrefix(path, "/api/1.0/attention/")
	}
	return ""
}

var _ = ginkgo.Describe("restart-precheck parity", func() {
	ginkgo.It("replays every captured case field by field", func() {
		fixtures := loadFixtures()
		replayed := 0

		ginkgo.By("card_is_live_channel", func() {
			trueSeen, falseSeen := false, false
			for _, c := range fixtures["card_is_live_channel"] {
				payloads, _ := c["payloads"].(map[string]any)
				got, err := cardIsLiveChannel(itemIDFromPayloads(payloads), fixtureGetter(payloads))
				if wantErr, _ := c["error"].(string); wantErr != "" {
					gomega.Expect(err).To(gomega.HaveOccurred(), "%s", c["name"])
					gomega.Expect(err.Error()).To(gomega.ContainSubstring(wantErr), "%s", c["name"])
				} else {
					gomega.Expect(err).NotTo(gomega.HaveOccurred(), "%s", c["name"])
					gomega.Expect(got).To(gomega.Equal(c["result"]), "%s", c["name"])
					if got {
						trueSeen = true
					} else {
						falseSeen = true
					}
				}
				replayed++
			}
			// A constant-returning port cannot produce both.
			gomega.Expect(trueSeen && falseSeen).To(gomega.BeTrue(), "card_is_live_channel never varied")
		})

		ginkgo.By("gate_is_answerable", func() {
			trueSeen, falseSeen := false, false
			for _, c := range fixtures["gate_is_answerable"] {
				payloads, _ := c["payloads"].(map[string]any)
				record, _ := c["record"].(map[string]any)
				entrypoint, _ := record["entrypoint"].(string)
				sessionID, _ := record["sessionId"].(string)
				closer, _ := c["closer"].(string)

				got := GateIsAnswerable(entrypoint, sessionID, closer, fixtureGetter(payloads))

				gomega.Expect(got).To(gomega.Equal(c["result"]), "%s", c["name"])
				if got {
					trueSeen = true
				} else {
					falseSeen = true
				}
				replayed++
			}
			gomega.Expect(trueSeen && falseSeen).To(gomega.BeTrue(), "gate_is_answerable never varied")
		})

		ginkgo.By("occupants and pid liveness", func() {
			for _, c := range fixtures["occupants"] {
				name, _ := c["name"].(string)
				switch name {
				case "pid-zero-is-not-alive":
					gomega.Expect(processAlive(0)).To(gomega.BeFalse())
				case "negative-pid-is-not-alive":
					gomega.Expect(processAlive(-1)).To(gomega.BeFalse())
				default:
					entries := map[string]sessionidentity.Entry{}
					raw, _ := c["entries"].([]any)
					for _, pair := range raw {
						fields, _ := pair.([]any)
						if len(fields) != 2 {
							continue
						}
						rec, _ := fields[1].(map[string]any)
						pid, _ := rec["pid"].(float64)
						cwd, _ := rec["cwd"].(string)
						// The map is keyed by session id, not by the fixture's path:
						// OtherOccupants compares the KEY against the target sid.
						sessionID, _ := rec["sessionId"].(string)
						entries[sessionID] = sessionidentity.Entry{PID: int(pid), CWD: cwd}
					}
					cwd, _ := c["cwd"].(string)
					sid, _ := c["sid"].(string)

					got := OtherOccupants(entries, cwd, sid)

					gomega.Expect(float64(got)).To(gomega.Equal(c["result"]), "%s", name)
				}
				replayed++
			}
		})

		ginkgo.By("reaches_headless", func() {
			trueSeen, falseSeen := false, false
			for _, c := range fixtures["reaches_headless"] {
				item, _ := c["item"].(map[string]any)
				got := reachesHeadless(item)
				gomega.Expect(got).To(gomega.Equal(c["result"]), "%s", c["name"])
				if got {
					trueSeen = true
				} else {
					falseSeen = true
				}
				replayed++
			}
			gomega.Expect(trueSeen && falseSeen).To(gomega.BeTrue(), "reaches_headless never varied")
		})

		ginkgo.By("refuse", func() {
			for _, c := range fixtures["refuse"] {
				reason, _ := c["name"].(string)
				detail, _ := c["detail"].(string)
				var buf bytes.Buffer

				code := Refuse(&buf, reason, detail)

				// The stdout key, not `result`: these cases carry no result, so a
				// result-only comparison would pass on nil == nil.
				gomega.Expect(code).To(gomega.Equal(int(c["exit"].(float64))), "%s", reason)
				gomega.Expect(buf.String()).To(gomega.Equal(c["stdout"]), "%s", reason)
				replayed++
			}
		})

		ginkgo.By("worktree", func() {
			for _, c := range fixtures["worktree"] {
				dir := ginkgo.GinkgoT().TempDir()
				verdict, tracked, untracked := WorktreeProbe(context.Background(), dir)
				want, _ := c["result"].([]any)
				gomega.Expect(string(verdict)).To(gomega.Equal(want[0]), "%s", c["name"])
				gomega.Expect(tracked).To(gomega.BeEmpty(), "%s", c["name"])
				gomega.Expect(float64(untracked)).To(gomega.Equal(want[2]), "%s", c["name"])
				replayed++
			}
		})

		// The count comes from the loaded fixture, never a literal: a replay that
		// ran nothing must not print 22.
		fmt.Printf("len(cases)=%d\n", replayed)
		gomega.Expect(replayed).To(gomega.Equal(22))
	})
})
