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
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Parity test for `live-workers`, asserted against the fixture captured from the Python
// (`testdata/cmdhelpers/capture_batch14.py`) before it was deleted.
//
// ⚠️ The fixture is the oracle and is never regenerated from this code — that would make
// the comparison self-referential.

// liveWorkerCase is one fixture case: the store it was built from and the expected run.
type liveWorkerCase struct {
	Name   string   `json:"name"`
	Args   []string `json:"args"`
	Stdout string   `json:"stdout"`
	Stderr string   `json:"stderr"`
	Exit   int      `json:"exit"`
}

// loadLiveWorkerCases decodes the fourteenth-batch fixture file.
func loadLiveWorkerCases() []liveWorkerCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "live_workers.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []liveWorkerCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

const (
	liveSID1    = "11111111-1111-4111-8111-111111111111"
	liveSID2    = "22222222-2222-4222-8222-222222222222"
	liveCluster = "33333333-3333-4333-8333-333333333333"
)

// liveStore builds the store each case was captured against, keyed by case name. The
// fixture records the RUN, not the store, so the inputs live here — one entry per case.
func liveStore(name, dir string, now time.Time) (string, bool) {
	stamp := func(file string, age int, body string) {
		path := filepath.Join(dir, file)
		gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
		at := now.Add(-time.Duration(age) * time.Second)
		gomega.Expect(os.Chtimes(path, at, at)).To(gomega.Succeed())
	}
	record := func(payload map[string]interface{}) string {
		body, err := json.Marshal(payload)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		return string(body)
	}
	switch name {
	case "lists one live worker":
		stamp(liveSID1+".json", 5, record(map[string]interface{}{"pid": 42, "mode": "headless"}))
	case "lists sorted by session id":
		stamp(liveSID2+".json", 5, record(map[string]interface{}{"pid": 2}))
		stamp(liveSID1+".json", 6, record(map[string]interface{}{"pid": 1}))
	case "an empty store is not an error":
		// nothing
	case "count prints the integer":
		stamp(liveSID1+".json", 5, record(map[string]interface{}{"pid": 42}))
	case "count of an empty store is zero":
		// nothing
	case "check LIVE":
		stamp(liveSID1+".json", 5, record(map[string]interface{}{"pid": 42}))
	case "check STALE":
		stamp(liveSID1+".json", 90, record(map[string]interface{}{"pid": 42}))
	case "check an absent id is STALE":
		// nothing
	case "a stale stamp is dropped from the list":
		stamp(liveSID1+".json", 90, record(map[string]interface{}{"pid": 42}))
	case "a fresh stamp with bad json is still live":
		stamp(liveSID1+".json", 5, "BAD")
	case "a stale cluster stamp with no mirror is unknown":
		stamp(liveCluster+".json", 90, record(map[string]interface{}{"pid": 7, "source": "cluster"}))
	case "a stale cluster stamp with a fresh mirror is dropped":
		stamp(liveCluster+".json", 90, record(map[string]interface{}{"pid": 7, "source": "cluster"}))
		stamp("_cluster-reachability.json", 5, "{}")
	case "check on an unknown cluster worker":
		stamp(liveCluster+".json", 90, record(map[string]interface{}{"pid": 7, "source": "cluster"}))
	case "count includes an unknown cluster worker":
		stamp(liveCluster+".json", 90, record(map[string]interface{}{"pid": 7, "source": "cluster"}))
	case "an unreadable store is UNKNOWN":
		path := filepath.Join(filepath.Dir(dir), "not-a-dir")
		gomega.Expect(os.WriteFile(path, []byte("x"), 0o600)).To(gomega.Succeed())
		return path, true
	}
	return dir, false
}

var _ = ginkgo.Describe("live-workers parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		age := regexp.MustCompile(`age \d+(\.\d+)?s`)
		stamped := regexp.MustCompile(`stamped \d+(\.\d+)?s ago`)
		for _, test := range loadLiveWorkerCases() {
			root := ginkgo.GinkgoT().TempDir()
			dir := filepath.Join(root, "store")
			gomega.Expect(os.MkdirAll(dir, 0o700)).To(gomega.Succeed())
			// The store is built relative to the same "now" the run uses, so a stamp's
			// age is the case's own offset and not a wall clock.
			store, isFile := liveStore(test.Name, dir, time.Now())
			args := append([]string{"--dir", store, "--ttl", "60"}, test.Args...)

			var stdout, stderr bytes.Buffer
			exit := runLiveWorkers(args, &stdout, &stderr)

			scrub := func(text string) string {
				text = age.ReplaceAllString(text, "age <N>s")
				text = stamped.ReplaceAllString(text, "stamped <N>s ago")
				text = regexp.MustCompile(regexp.QuoteMeta(store)).ReplaceAllString(text, "<DIR>")
				return regexp.MustCompile(regexp.QuoteMeta(root)).ReplaceAllString(text, "<ROOT>")
			}
			_ = isFile
			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gomega.Expect(scrub(stdout.String())).To(gomega.Equal(test.Stdout), test.Name+": stdout")
			gomega.Expect(scrub(stderr.String())).To(gomega.Equal(test.Stderr), test.Name+": stderr")
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("live-workers"))
	})
})
