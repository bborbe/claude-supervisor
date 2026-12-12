// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Parity test for `heartbeat-state`, asserted against the fixture captured from the Python
// (`testdata/cmdhelpers/capture_batch13.py`) before it was deleted.
//
// ⚠️ The fixture is the oracle and is never regenerated from this code — that would make
// the comparison self-referential.

// heartbeatStateCase is one fixture case: the args, the expected run and the state records
// left behind.
type heartbeatStateCase struct {
	Name    string                            `json:"name"`
	Args    []string                          `json:"args"`
	Stdout  string                            `json:"stdout"`
	Stderr  string                            `json:"stderr"`
	Exit    int                               `json:"exit"`
	Records map[string]map[string]interface{} `json:"records"`
}

// loadHeartbeatStateCases decodes the thirteenth-batch fixture file.
func loadHeartbeatStateCases() []heartbeatStateCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "heartbeat_state.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []heartbeatStateCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// heartbeatStateInput returns each case's stdin payload and the two switches the fixture
// records only implicitly (the kill switch and a seeded record), keyed by case name.
func heartbeatStateInput() map[string]struct {
	payload string
	off     bool
	seed    bool
} {
	sid := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	return map[string]struct {
		payload string
		off     bool
		seed    bool
	}{
		"records busy":                      {payload: `{"session_id":"` + sid + `"}`},
		"records idle":                      {payload: `{"session_id":"` + sid + `"}`},
		"records waiting-on-operator":       {payload: `{"session_id":"` + sid + `"}`},
		"clear removes the record":          {payload: `{"session_id":"` + sid + `"}`, seed: true},
		"clear with no record is silent":    {payload: `{"session_id":"` + sid + `"}`},
		"an unknown state writes nothing":   {payload: `{"session_id":"` + sid + `"}`},
		"no argument writes nothing":        {payload: `{"session_id":"` + sid + `"}`},
		"a traversal id writes nothing":     {payload: `{"session_id":"../evil"}`},
		"a dot id writes nothing":           {payload: `{"session_id":"."}`},
		"an id with a slash writes nothing": {payload: `{"session_id":"a/b"}`},
		"no session id writes nothing":      {payload: `{}`},
		"the kill switch writes nothing":    {payload: `{"session_id":"` + sid + `"}`, off: true},
		"unparseable stdin writes nothing":  {payload: `not json`},
		"an empty payload writes nothing":   {payload: ``},
	}
}

var _ = ginkgo.Describe("heartbeat-state parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		inputs := heartbeatStateInput()
		stamp := regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{6}Z`)
		for _, test := range loadHeartbeatStateCases() {
			dir := ginkgo.GinkgoT().TempDir()
			input := inputs[test.Name]
			ginkgo.GinkgoT().Setenv("SUPERVISOR_HEARTBEAT_STATE_DIR", dir)
			gomega.Expect(os.Unsetenv("SUPERVISOR_HEARTBEAT_STATE")).To(gomega.Succeed())
			if input.off {
				ginkgo.GinkgoT().Setenv("SUPERVISOR_HEARTBEAT_STATE", "off")
			}
			if input.seed {
				gomega.Expect(os.WriteFile(
					filepath.Join(dir, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa.json"),
					[]byte(`{"session_id":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa","state":"idle","at":"2026-01-01T00:00:00Z"}`+"\n"),
					0o600)).To(gomega.Succeed())
			}

			var stdout, stderr bytes.Buffer
			exit := runHeartbeatState(test.Args, strings.NewReader(input.payload), false)

			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gomega.Expect(stdout.String()).To(gomega.Equal(test.Stdout), test.Name+": stdout")
			gomega.Expect(stderr.String()).To(gomega.Equal(test.Stderr), test.Name+": stderr")

			records := map[string]map[string]interface{}{}
			entries, err := os.ReadDir(dir)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			for _, entry := range entries {
				body, err := os.ReadFile(filepath.Join(dir, entry.Name()))
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				var payload map[string]interface{}
				gomega.Expect(json.Unmarshal(body, &payload)).To(gomega.Succeed())
				if at, ok := payload["at"].(string); ok {
					gomega.Expect(stamp.MatchString(at)).To(gomega.BeTrue(), test.Name+": at shape")
					payload["at"] = "<TS>"
				}
				records[entry.Name()] = payload
			}
			gomega.Expect(records).To(gomega.Equal(test.Records), test.Name+": records")
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("heartbeat-state"))
	})
})
