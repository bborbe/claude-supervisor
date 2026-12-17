// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package approvednotstarted_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/approvednotstarted"
	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

func TestApprovedNotStarted(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "approvednotstarted suite")
}

// parityCase is one captured Python invocation.
type parityCase struct {
	Argv   []string `json:"argv"`
	Exit   int      `json:"exit"`
	Stdout string   `json:"stdout"`
	Stderr string   `json:"stderr"`
}

func testdataPath() string {
	dir, err := os.Getwd()
	Expect(err).NotTo(HaveOccurred())
	return filepath.Join(dir, "testdata")
}

// liveRegistryFor reads the fixture sessions directory as if every record were live.
func liveRegistryFor(registryDir string) (fleetboard.Registry, bool) {
	if filepath.Base(registryDir) != "sessions" {
		return nil, false
	}
	files, err := filepath.Glob(filepath.Join(registryDir, "*.json"))
	if err != nil || len(files) == 0 {
		return nil, false
	}
	out := fleetboard.Registry{}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		Expect(err).NotTo(HaveOccurred())
		var entry map[string]any
		Expect(json.Unmarshal(raw, &entry)).To(Succeed())
		sid, _ := entry["sessionId"].(string)
		if sid == "" {
			continue
		}
		out[sid] = fleetboard.RegistryEntry{
			Status: stringField(entry, "status"),
			Name:   stringField(entry, "name"),
			Cwd:    stringField(entry, "cwd"),
		}
	}
	return out, true
}

func mustParseTime(value string) time.Time {
	parsed, err := time.Parse(time.RFC3339, value)
	Expect(err).NotTo(HaveOccurred())
	return parsed
}

func stringField(entry map[string]any, key string) string {
	value, _ := entry[key].(string)
	return value
}

func fixtureDeps() approvednotstarted.Deps {
	deps := approvednotstarted.DefaultDeps()
	deps.Context = context.Background()
	deps.LiveRegistry = func(
		_ context.Context, registryDir, _ string, _ time.Time,
	) (fleetboard.Registry, bool) {
		return liveRegistryFor(registryDir)
	}
	deps.Colours = func(context.Context) map[string]string { return map[string]string{} }
	deps.LoopSlugs = func() map[string]bool { return map[string]bool{} }
	return deps
}

var _ = Describe("approved-not-started", func() {
	var previousClaims string
	var hadClaims bool

	BeforeEach(func() {
		previousClaims, hadClaims = os.LookupEnv("SUPERVISOR_TASK_CLAIMS")
		Expect(os.Setenv("SUPERVISOR_TASK_CLAIMS", filepath.Join(testdataPath(), "task-claims.json"))).To(Succeed())
	})

	AfterEach(func() {
		if hadClaims {
			_ = os.Setenv("SUPERVISOR_TASK_CLAIMS", previousClaims)
		} else {
			_ = os.Unsetenv("SUPERVISOR_TASK_CLAIMS")
		}
	})

	replayCases := func(filename string) {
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
			code := approvednotstarted.Main(argv, deps)
			Expect(code).To(Equal(c.Exit), "argv=%v", c.Argv)
			Expect(stdout.String()).To(Equal(strings.ReplaceAll(c.Stdout, "<TESTDATA>", td)), "argv=%v", c.Argv)
			Expect(stderr.String()).To(Equal(strings.ReplaceAll(c.Stderr, "<TESTDATA>", td)), "argv=%v", c.Argv)
		}
	}

	It("matches the captured Python parity", func() {
		replayCases("python_parity.json")
	})

	It("matches the held-out Python golden", func() {
		replayCases("held_out.json")
	})

	It("refuses a missing --tasks-dir flag with exit 2", func() {
		var stdout, stderr bytes.Buffer
		deps := fixtureDeps()
		deps.Stdout = &stdout
		deps.Stderr = &stderr
		code := approvednotstarted.Main(nil, deps)
		Expect(code).To(Equal(2))
		Expect(stdout.String()).To(BeEmpty())
		Expect(stderr.String()).To(ContainSubstring("--tasks-dir"))
	})
})

var _ = Describe("ReadLiveRegistry", func() {
	It("keeps a live session and drops a dead one", func() {
		dir := GinkgoT().TempDir()
		GinkgoT().Setenv("ATTENTION_STORE_URL", "http://127.0.0.1:1")
		GinkgoT().Setenv("SUPERVISOR_HEARTBEAT_DIR", GinkgoT().TempDir())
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
		registry, ok := approvednotstarted.ReadLiveRegistry(
			context.Background(), dir, "", mustParseTime("2026-10-30T12:00:00Z"),
		)
		Expect(ok).To(BeTrue())
		Expect(registry).To(HaveKey("aaaabbbb-0000-0000-0000-000000000001"))
		Expect(registry["aaaabbbb-0000-0000-0000-000000000001"].Name).To(Equal("Live Manager"))
		Expect(registry).NotTo(HaveKey("aaaabbbb-0000-0000-0000-0000000000ff"))
	})

	It("refuses an empty degraded read (store unreachable, nothing live locally)", func() {
		dir := GinkgoT().TempDir()
		GinkgoT().Setenv("ATTENTION_STORE_URL", "http://127.0.0.1:1")
		GinkgoT().Setenv("SUPERVISOR_HEARTBEAT_DIR", GinkgoT().TempDir())
		registry, ok := approvednotstarted.ReadLiveRegistry(
			context.Background(), dir, "", mustParseTime("2026-10-30T12:00:00Z"),
		)
		Expect(ok).To(BeFalse())
		Expect(registry).To(BeNil())
	})

	It("refuses an unreadable registry directory", func() {
		registry, ok := approvednotstarted.ReadLiveRegistry(
			context.Background(),
			filepath.Join(GinkgoT().TempDir(), "missing"),
			"",
			mustParseTime("2026-10-30T12:00:00Z"),
		)
		Expect(ok).To(BeFalse())
		Expect(registry).To(BeNil())
	})
})
