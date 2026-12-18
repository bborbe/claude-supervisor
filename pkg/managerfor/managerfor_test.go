// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfor_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/managerfor"
)

func TestManagerFor(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "managerfor suite")
}

// parityCase is one captured Python invocation.
type parityCase struct {
	Argv   []string `json:"argv"`
	Exit   int      `json:"exit"`
	Stdout string   `json:"stdout"`
	Stderr string   `json:"stderr"`
}

// testdataPath resolves <TESTDATA> against this package's testdata directory.
func testdataPath() string {
	dir, err := os.Getwd()
	Expect(err).NotTo(HaveOccurred())
	return filepath.Join(dir, "testdata")
}

// fixtureLiveRegistry answers the fixture's session registry without reading the
// captured pid (which belonged to the Python capture process).
func fixtureLiveRegistry(_ context.Context, registryDir string) (fleetboard.Registry, bool) {
	if registryDir == "" {
		return fleetboard.Registry{}, true
	}
	if filepath.Base(registryDir) != "sessions" {
		return nil, false
	}
	return fleetboard.Registry{
		"aaaabbbb-0000-0000-0000-000000000001": {
			Status: "idle",
			Name:   "Sample Topic Manager",
			Cwd:    "/vault",
		},
		"aaaabbbb-0000-0000-0000-000000000002": {
			Status: "idle",
			Name:   "Direct Goal Manager",
			Cwd:    "/vault",
		},
	}, true
}

func fixtureDeps() managerfor.Deps {
	deps := managerfor.DefaultDeps()
	deps.Context = context.Background()
	deps.LiveRegistry = fixtureLiveRegistry
	deps.Colours = func(context.Context) map[string]string { return map[string]string{} }
	deps.LoopSlugs = func() map[string]bool { return map[string]bool{} }
	return deps
}

func replayCases(filename string) {
	raw, err := os.ReadFile(filepath.Join(testdataPath(), filename))
	Expect(err).NotTo(HaveOccurred())
	var cases []parityCase
	Expect(json.Unmarshal(raw, &cases)).To(Succeed())
	Expect(cases).NotTo(BeEmpty())
	td := testdataPath()
	for _, c := range cases {
		argv := make([]string, len(c.Argv))
		for i, arg := range c.Argv {
			argv[i] = strings.ReplaceAll(arg, "<TESTDATA>", td)
		}
		var stdout, stderr bytes.Buffer
		deps := fixtureDeps()
		deps.Stdout = &stdout
		deps.Stderr = &stderr
		code := managerfor.Main(argv, deps)
		Expect(code).To(Equal(c.Exit), "argv=%v", c.Argv)
		Expect(stdout.String()).To(Equal(strings.ReplaceAll(c.Stdout, "<TESTDATA>", td)), "argv=%v", c.Argv)
		Expect(stderr.String()).To(Equal(strings.ReplaceAll(c.Stderr, "<TESTDATA>", td)), "argv=%v", c.Argv)
	}
}

var _ = Describe("manager-for", func() {
	It("matches the captured Python parity", func() {
		replayCases("python_parity.json")
	})

	It("matches the held-out Python golden", func() {
		replayCases("held_out.json")
	})

	It("refuses a missing required flag with exit 2", func() {
		var stdout, stderr bytes.Buffer
		deps := fixtureDeps()
		deps.Stdout = &stdout
		deps.Stderr = &stderr
		code := managerfor.Main([]string{"--goal", "Sample Goal"}, deps)
		Expect(code).To(Equal(2))
		Expect(stdout.String()).To(BeEmpty())
		Expect(stderr.String()).To(ContainSubstring("--vault"))
	})

	It("reports a timed-out context as exit 2", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var stdout, stderr bytes.Buffer
		deps := fixtureDeps()
		deps.Context = ctx
		deps.Stdout = &stdout
		deps.Stderr = &stderr
		code := managerfor.Main([]string{
			"--goal", "Sample Goal",
			"--vault", filepath.Join(testdataPath(), "vault"),
		}, deps)
		Expect(code).To(Equal(2))
		Expect(stderr.String()).To(ContainSubstring("timed out"))
	})

	It("answers no manager for an unknown goal in text mode", func() {
		var stdout, stderr bytes.Buffer
		deps := fixtureDeps()
		deps.Stdout = &stdout
		deps.Stderr = &stderr
		code := managerfor.Main([]string{
			"--goal", "No Such Goal",
			"--vault", filepath.Join(testdataPath(), "vault"),
			"--registry-dir", filepath.Join(testdataPath(), "sessions"),
		}, deps)
		Expect(code).To(Equal(0))
		Expect(stdout.String()).To(Equal("no manager\n"))
		Expect(stderr.String()).To(BeEmpty())
	})
})

var _ = Describe("LiveRegistry", func() {
	It("keeps a live session and drops a dead one", func() {
		dir := GinkgoT().TempDir()
		live := map[string]any{
			"sessionId": "aaaabbbb-0000-0000-0000-000000000001",
			"pid":       os.Getpid(),
			"name":      "Live Manager",
			"status":    "idle",
			"cwd":       "/vault",
		}
		dead := map[string]any{
			"sessionId": "aaaabbbb-0000-0000-0000-0000000000ff",
			"pid":       999999,
			"name":      "Dead Manager",
			"status":    "idle",
			"cwd":       "/vault",
		}
		for name, entry := range map[string]map[string]any{"1.json": live, "2.json": dead} {
			raw, err := json.Marshal(entry)
			Expect(err).NotTo(HaveOccurred())
			Expect(os.WriteFile(filepath.Join(dir, name), raw, 0o600)).To(Succeed())
		}
		registry, ok := managerfor.LiveRegistry(context.Background(), dir)
		Expect(ok).To(BeTrue())
		Expect(registry).To(HaveKey("aaaabbbb-0000-0000-0000-000000000001"))
		Expect(registry["aaaabbbb-0000-0000-0000-000000000001"].Name).To(Equal("Live Manager"))
		Expect(registry).NotTo(HaveKey("aaaabbbb-0000-0000-0000-0000000000ff"))
	})

	It("refuses an unreadable registry directory", func() {
		registry, ok := managerfor.LiveRegistry(context.Background(), filepath.Join(GinkgoT().TempDir(), "missing"))
		Expect(ok).To(BeFalse())
		Expect(registry).To(BeNil())
	})
})
