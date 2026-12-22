// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package resourcelock_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/resourcelock"
)

func TestResourceLock(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Resource Lock Suite")
}

const (
	goldenPath    = "testdata/resource_lock_golden.jsonl"
	cliGoldenPath = "testdata/resource_lock_cli.json"
)

type lockWant struct {
	Resource  string   `json:"resource"`
	Exclusive bool     `json:"exclusive"`
	Order     []string `json:"order"`
}

type goldenWant struct {
	Locks      map[string]lockWant `json:"locks"`
	Verdict    string              `json:"verdict"`
	Holder     map[string]any      `json:"holder"`
	HolderGoal string              `json:"holder_goal"`
	HolderSess string              `json:"holder_session"`
	Lines      []string            `json:"lines"`
	Code       int                 `json:"code"`
	Topic      string              `json:"topic"`
	Resources  []string            `json:"resources"`
	Reason     string              `json:"reason"`
	Leaked     map[string]any      `json:"leaked"`
}

type goldenRow struct {
	Name           string         `json:"name"`
	Fn             string         `json:"fn"`
	Text           string         `json:"text"`
	LockState      map[string]any `json:"lock_state"`
	Resource       string         `json:"resource"`
	Goal           string         `json:"goal"`
	Session        string         `json:"session"`
	Liveness       string         `json:"liveness"`
	Topic          string         `json:"topic"`
	DeclaringTopic string         `json:"declaring_topic"`
	VaultKind      string         `json:"vault_kind"`
	Resources      []string       `json:"resources"`
	Want           goldenWant     `json:"want"`
}

type cliCase struct {
	Name         string            `json:"name"`
	Argv         []string          `json:"argv"`
	OwnerTopic   string            `json:"owner_topic"`
	OwnerVerdict string            `json:"owner_verdict"`
	LockState    map[string]any    `json:"lock_state"`
	VaultKind    string            `json:"vault_kind"`
	Files        map[string]string `json:"files"`
	Want         struct {
		Exit   int    `json:"exit"`
		Stdout string `json:"stdout"`
		Stderr string `json:"stderr"`
	} `json:"want"`
}

func holderString(holder map[string]any, key string) string {
	if value, ok := holder[key].(string); ok {
		return value
	}
	return ""
}

func livenessFor(kind string) func(string) (bool, error) {
	switch kind {
	case "live":
		return func(string) (bool, error) { return true, nil }
	case "absent":
		return func(string) (bool, error) { return false, nil }
	case "boom":
		return func(string) (bool, error) { return false, errors.New("instrument down") }
	default:
		return func(string) (bool, error) { return true, nil }
	}
}

func seedHolders(topic string, vault string, lockState map[string]any) {
	for resource, raw := range lockState {
		holder, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		path := resourcelock.LockPath(vault, topic, resource)
		gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
		data, err := json.MarshalIndent(holder, "", "  ")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(path, data, 0o644)).To(gomega.Succeed())
	}
}

func setupVault(topic string) string {
	tmpDir := ginkgo.GinkgoT().TempDir()
	page := "---\npage_type: topic\nstatus: in_progress\n---\n\n# Resource Locks\n\n## gpu\n\n" +
		"- **Resource:** sun GPU, 16 GB\n- **Exclusive:** yes\n- **Order:**\n" +
		"  1. [[Elin Carries a VYRMA-Style Music Video]]\n" +
		"  2. [[Create AI-Generated Videos with Consistent Character]]\n" +
		"  3. [[Poppy Presents Her First Educational Video]]\n\n" +
		"## render-farm\n\n- **Resource:** shared render farm\n- **Exclusive:** no\n- **Order:**\n" +
		"  1. [[Some Goal]]\n"
	gomega.Expect(os.MkdirAll(filepath.Join(tmpDir, "vault", "23 Topics"), 0o755)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(filepath.Join(tmpDir, "vault", "23 Topics", topic+".md"), []byte(page), 0o644)).
		To(gomega.Succeed())
	gomega.Expect(os.MkdirAll(filepath.Join(tmpDir, "vault2", "23 Topics"), 0o755)).To(gomega.Succeed())
	twoPage := "# Resource Locks\n\n## a\n\n- **Resource:** A\n- **Order:**\n  1. [[Goal X]]\n\n" +
		"## b\n\n- **Resource:** B\n- **Order:**\n  1. [[Goal X]]\n"
	gomega.Expect(os.WriteFile(filepath.Join(tmpDir, "vault2", "23 Topics", "Two.md"), []byte(twoPage), 0o644)).
		To(gomega.Succeed())
	return tmpDir
}

var _ = ginkgo.Describe("resource-lock parity", func() {
	ginkgo.It("matches the captured Python golden rows", func() {
		file, err := os.Open(goldenPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		defer file.Close()
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		count := 0
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				continue
			}
			count++
			var row goldenRow
			gomega.Expect(json.Unmarshal([]byte(line), &row)).To(gomega.Succeed())
			tmpDir := setupVault("Test Topic")
			ginkgo.GinkgoT().Setenv("RESOURCE_LOCK_DIR", filepath.Join(tmpDir, "locks"))
			vault := filepath.Join(tmpDir, "vault")
			topic := "Test Topic"
			if row.VaultKind == "two" {
				vault = filepath.Join(tmpDir, "vault2")
				topic = "Two"
			}
			seedHolders(topic, vault, row.LockState)
			switch row.Fn {
			case "parse_locks":
				locks := resourcelock.ParseLocks(row.Text)
				got := map[string]lockWant{}
				for slug, lock := range locks.BySlug {
					got[slug] = lockWant{Resource: lock.Resource, Exclusive: lock.Exclusive, Order: lock.Order}
				}
				gomega.Expect(got).To(gomega.Equal(row.Want.Locks), row.Name+": locks")
			case "check":
				verdict, holder := resourcelock.Check(vault, topic, row.Resource, row.Goal, livenessFor(row.Liveness))
				gomega.Expect(verdict).To(gomega.Equal(row.Want.Verdict), row.Name+": verdict")
				gomega.Expect(holder).To(gomega.Equal(row.Want.Holder), row.Name+": holder")
			case "acquire":
				verdict, holder := resourcelock.Acquire(vault, topic, row.Resource, row.Goal, row.Session, livenessFor(row.Liveness))
				gomega.Expect(verdict).To(gomega.Equal(row.Want.Verdict), row.Name+": verdict")
				gomega.Expect(holderString(holder, "holder_goal")).To(gomega.Equal(row.Want.HolderGoal), row.Name+": holder_goal")
				gomega.Expect(holderString(holder, "holder_session")).To(gomega.Equal(row.Want.HolderSess), row.Name+": holder_session")
			case "release":
				verdict, holder := resourcelock.Release(vault, topic, row.Resource, row.Goal)
				gomega.Expect(verdict).To(gomega.Equal(row.Want.Verdict), row.Name+": verdict")
				gomega.Expect(holderString(holder, "holder_goal")).To(gomega.Equal(row.Want.HolderGoal), row.Name+": holder_goal")
			case "show":
				lines, code := resourcelock.Show(vault, row.Topic)
				gomega.Expect(lines).To(gomega.Equal(row.Want.Lines), row.Name+": lines")
				gomega.Expect(code).To(gomega.Equal(row.Want.Code), row.Name+": code")
			case "resolve_goal":
				deps := resourcelock.Deps{
					DeclaringTopic: func(string, string) (string, string) {
						return row.DeclaringTopic, ""
					},
				}
				resolvedTopic, resources, reason := resourcelock.ResolveGoal(vault, row.Goal, deps)
				gomega.Expect(resolvedTopic).To(gomega.Equal(row.Want.Topic), row.Name+": topic")
				gomega.Expect(resources).To(gomega.Equal(row.Want.Resources), row.Name+": resources")
				gomega.Expect(reason).To(gomega.Equal(row.Want.Reason), row.Name+": reason")
			case "acquire_all":
				verdict, _ := resourcelock.AcquireAll(vault, topic, row.Resources, row.Goal, row.Session, livenessFor(row.Liveness))
				gomega.Expect(verdict).To(gomega.Equal(row.Want.Verdict), row.Name+": verdict")
				path := resourcelock.LockPath(vault, topic, "a")
				_, statErr := os.Stat(path)
				gomega.Expect(os.IsNotExist(statErr)).To(gomega.BeTrue(), row.Name+": leaked lock file")
				gomega.Expect(row.Want.Leaked).To(gomega.BeEmpty(), row.Name+": fixture leaked must be empty")
			default:
				ginkgo.Fail("unknown fixture fn: " + row.Fn)
			}
		}
		gomega.Expect(scanner.Err()).NotTo(gomega.HaveOccurred())
		gomega.Expect(count).To(gomega.BeNumerically(">=", 22))
	})

	ginkgo.It("runs with python3 absent from PATH and never spawns python", func() {
		ginkgo.GinkgoT().Setenv("PATH", "")
		tmpDir := setupVault("Test Topic")
		ginkgo.GinkgoT().Setenv("RESOURCE_LOCK_DIR", filepath.Join(tmpDir, "locks"))
		vault := filepath.Join(tmpDir, "vault")
		deps := resourcelock.Deps{
			SessionVerdict: func(_ context.Context, _ string) (string, error) {
				return "LIVE", nil
			},
			DeclaringTopic: func(string, string) (string, string) {
				return "Test Topic", ""
			},
		}
		var stdout, stderr bytes.Buffer
		code := resourcelock.Run([]string{"--vault", vault, "--topic", "Test Topic", "--resource", "gpu", "--goal", "Goal A", "--check"}, &stdout, &stderr, deps)
		gomega.Expect(code).To(gomega.Equal(0), stderr.String())
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("go"))
		entries, err := os.ReadDir(".")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
				continue
			}
			body, err := os.ReadFile(entry.Name())
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(strings.Contains(string(body), "python3")).To(gomega.BeFalse(), entry.Name())
		}
	})

	ginkgo.It("matches the captured Python CLI output", func() {
		file, err := os.Open(cliGoldenPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		defer file.Close()
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		count := 0
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				continue
			}
			count++
			var test cliCase
			gomega.Expect(json.Unmarshal([]byte(line), &test)).To(gomega.Succeed())
			tmpDir := ginkgo.GinkgoT().TempDir()
			ginkgo.GinkgoT().Setenv("RESOURCE_LOCK_DIR", filepath.Join(tmpDir, "locks"))
			for name, content := range test.Files {
				path := filepath.Join(tmpDir, name)
				gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
				gomega.Expect(os.WriteFile(path, []byte(content), 0o644)).To(gomega.Succeed())
			}
			vault := filepath.Join(tmpDir, "vault")
			topic := "Test Topic"
			if test.VaultKind == "two" {
				vault = filepath.Join(tmpDir, "vault2")
				topic = "Two"
			}
			seedHolders(topic, vault, test.LockState)
			argv := make([]string, 0, len(test.Argv))
			for _, arg := range test.Argv {
				argv = append(argv, strings.ReplaceAll(arg, "__TMP__", tmpDir))
			}
			ownerTopic := test.OwnerTopic
			ownerVerdict := test.OwnerVerdict
			deps := resourcelock.Deps{
				SessionVerdict: func(_ context.Context, _ string) (string, error) {
					return ownerVerdict, nil
				},
				DeclaringTopic: func(string, string) (string, string) {
					return ownerTopic, ""
				},
			}
			var stdout, stderr bytes.Buffer
			code := resourcelock.Run(argv, &stdout, &stderr, deps)
			gomega.Expect(code).To(gomega.Equal(test.Want.Exit), test.Name+": exit")
			gomega.Expect(strings.ReplaceAll(stdout.String(), tmpDir, "__TMP__")).
				To(gomega.Equal(test.Want.Stdout), test.Name+": stdout")
			gomega.Expect(strings.ReplaceAll(stderr.String(), tmpDir, "__TMP__")).
				To(gomega.Equal(test.Want.Stderr), test.Name+": stderr")
		}
		gomega.Expect(scanner.Err()).NotTo(gomega.HaveOccurred())
		gomega.Expect(count).To(gomega.BeNumerically(">=", 19))
	})
})
