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

	"github.com/bborbe/claude-supervisor/pkg/clusterheartbeat"
)

// Parity test for `cluster-heartbeat`, asserted against the fixture captured from the
// Python (`testdata/cmdhelpers/capture_batch22.py`) before it was deleted.
//
// ⚠️ The fixture is the oracle and is never regenerated from this code.
//
// Every case runs against a fake cluster wrapper whose ConfigMap is built at call time
// from `refreshedAt` offsets, so the stamps are live at both capture and replay. The
// numeric age and the timestamp therefore move with the wall clock and are scrubbed on
// both sides — they are not a contract; the verdicts, exit codes and messages are.

type clusterHeartbeatCase struct {
	Name   string            `json:"name"`
	Argv   []string          `json:"argv"`
	Env    map[string]string `json:"env"`
	Stdout string            `json:"stdout"`
	Stderr string            `json:"stderr"`
	Exit   int               `json:"exit"`
}

const fakeKubectl = `#!/usr/bin/env python3
import datetime, json, os, sys

stamps = json.loads(os.environ.get("FAKE_STAMPS", "{}"))
body = os.environ.get("FAKE_BODY")
code = int(os.environ.get("FAKE_EXIT", "0"))
if body is not None:
    sys.stdout.write(body)
else:
    now = datetime.datetime.now(datetime.timezone.utc)
    data = {}
    for sid, offset in stamps.items():
        at = (now + datetime.timedelta(seconds=offset)).isoformat().replace("+00:00", "Z")
        data[sid] = json.dumps({"refreshedAt": at})
    sys.stdout.write(json.dumps({"data": data}))
sys.exit(code)
`

var (
	clusterAgeText   = regexp.MustCompile(`age [0-9.]+s`)
	clusterAgeJSON   = regexp.MustCompile(`"age_seconds": [0-9.]+`)
	clusterRefreshed = regexp.MustCompile(`"refreshed_at": "[^"]*"`)
	clusterArgparse  = regexp.MustCompile(`(?s)^usage:.*?error:.*\n`)
)

func scrubCluster(text string) string {
	text = clusterAgeText.ReplaceAllString(text, "age <AGE>s")
	text = clusterAgeJSON.ReplaceAllString(text, `"age_seconds": <AGE>`)
	text = clusterRefreshed.ReplaceAllString(text, `"refreshed_at": "<AT>"`)
	text = clusterArgparse.ReplaceAllString(text, "<ARGPARSE>")
	return text
}

func loadClusterHeartbeatCases() []clusterHeartbeatCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "cluster_heartbeat.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []clusterHeartbeatCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

var _ = ginkgo.Describe("cluster-heartbeat parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		for _, test := range loadClusterHeartbeatCases() {
			dir := ginkgo.GinkgoT().TempDir()
			fake := filepath.Join(dir, "fake-kubectl")
			gomega.Expect(os.WriteFile(fake, []byte(fakeKubectl), 0o755)).To(gomega.Succeed())

			// Save and restore the env around each case: a case must not leak into the
			// next, and an unset FAKE_BODY is not the same as an empty one.
			keys := []string{
				"FAKE_STAMPS", "FAKE_BODY", "FAKE_EXIT",
				"SUPERVISOR_CLUSTER_CMD", "SUPERVISOR_CLUSTER_NAMESPACE", "SUPERVISOR_CLUSTER_CONFIGMAP",
			}
			saved := map[string]*string{}
			for _, key := range keys {
				if value, ok := os.LookupEnv(key); ok {
					copied := value
					saved[key] = &copied
				} else {
					saved[key] = nil
				}
				gomega.Expect(os.Unsetenv(key)).To(gomega.Succeed())
			}
			defer func() {
				for key, value := range saved {
					if value == nil {
						_ = os.Unsetenv(key)
					} else {
						_ = os.Setenv(key, *value)
					}
				}
			}()
			for key, value := range test.Env {
				gomega.Expect(os.Setenv(key, strings.ReplaceAll(value, "<ROOT>", dir))).To(gomega.Succeed())
			}

			argv := make([]string, 0, len(test.Argv))
			for _, argument := range test.Argv {
				argv = append(argv, strings.ReplaceAll(argument, "<ROOT>", dir))
			}

			var stdout, stderr bytes.Buffer
			exit := clusterheartbeat.Run(argv, &stdout, &stderr)

			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gotOut := scrubCluster(strings.ReplaceAll(stdout.String(), dir, "<ROOT>"))
			gomega.Expect(gotOut).To(gomega.Equal(scrubCluster(test.Stdout)), test.Name+": stdout")
			gotErr := scrubCluster(strings.ReplaceAll(stderr.String(), dir, "<ROOT>"))
			gomega.Expect(gotErr).To(gomega.Equal(scrubCluster(test.Stderr)), test.Name+": stderr")
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("cluster-heartbeat"))
	})
})
