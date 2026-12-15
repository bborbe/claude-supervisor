// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package clusterheartbeat_test

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/clusterheartbeat"
)

func TestClusterHeartbeat(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "cluster-heartbeat suite")
}

// These cover the argument surface and the store logic against a fixed clock, which the
// parity fixture cannot see (it scrubs the wall-clock ages and always passes well-formed
// flags).
var _ = ginkgo.Describe("cluster-heartbeat", func() {
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	stamp := func(offsetSeconds int) string {
		return now.Add(time.Duration(offsetSeconds) * time.Second).
			Format("2006-01-02T15:04:05.000000Z")
	}

	ginkgo.It("refuses a missing --check value", func() {
		var stdout, stderr bytes.Buffer
		exit := clusterheartbeat.RunWith([]string{"--check"}, &stdout, &stderr, nil, now)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("argument --check: expected one argument"))
	})

	ginkgo.It("refuses a non-integer --ttl", func() {
		var stdout, stderr bytes.Buffer
		exit := clusterheartbeat.RunWith([]string{"--ttl", "x"}, &stdout, &stderr, nil, now)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("invalid int value: 'x'"))
	})

	ginkgo.It("refuses an unknown flag", func() {
		var stdout, stderr bytes.Buffer
		exit := clusterheartbeat.RunWith([]string{"--wat"}, &stdout, &stderr, nil, now)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("unrecognized arguments: --wat"))
	})

	ginkgo.It("keeps a stamp inside the ttl and drops one at or past it", func() {
		runner := func(argv []string) (string, string, int, error) {
			body, _ := json.Marshal(map[string]any{"data": map[string]string{
				"aaaaaaaa": `{"refreshedAt":"` + stamp(-59) + `"}`,
				"bbbbbbbb": `{"refreshedAt":"` + stamp(-60) + `"}`,
			}})
			return string(body), "", 0, nil
		}
		stamps, ok := clusterheartbeat.ReadStore("kubectl", "", "", 60, now, runner)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(stamps).To(gomega.HaveLen(1))
		gomega.Expect(stamps[0].SessionID).To(gomega.Equal("aaaaaaaa"))
		gomega.Expect(stamps[0].AgeSeconds).To(gomega.Equal(59.0))
	})

	ginkgo.It("answers UNKNOWN for a non-zero exit, an empty body is an empty list", func() {
		failing := func(argv []string) (string, string, int, error) { return "", "boom", 1, nil }
		stamps, ok := clusterheartbeat.ReadStore("kubectl", "", "", 60, now, failing)
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(stamps).To(gomega.BeNil())

		empty := func(argv []string) (string, string, int, error) { return "", "", 0, nil }
		stamps, ok = clusterheartbeat.ReadStore("kubectl", "", "", 60, now, empty)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(stamps).To(gomega.BeEmpty())
	})

	ginkgo.It("passes the --ignore-not-found flag to the cluster wrapper", func() {
		var got []string
		runner := func(argv []string) (string, string, int, error) {
			got = argv
			return "", "", 0, nil
		}
		_, _ = clusterheartbeat.ReadStore("kubectl", "prod", "cm1", 60, now, runner)
		gomega.Expect(strings.Join(got, " ")).To(gomega.Equal(
			"kubectl get configmap cm1 -n prod -o json --ignore-not-found"))
	})

	ginkgo.It("honours SUPERVISOR_CLUSTER_CMD", func() {
		gomega.Expect(os.Setenv("SUPERVISOR_CLUSTER_CMD", "kubectlnukeprod")).To(gomega.Succeed())
		defer func() { _ = os.Unsetenv("SUPERVISOR_CLUSTER_CMD") }()
		gomega.Expect(clusterheartbeat.ClusterCmd()).To(gomega.Equal("kubectlnukeprod"))
	})
})
