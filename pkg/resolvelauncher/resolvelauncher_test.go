// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package resolvelauncher_test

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

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/resolvelauncher"
)

func TestResolveLauncher(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "resolvelauncher suite")
}

type parityCase struct {
	Argv   []string          `json:"argv"`
	Env    map[string]string `json:"env"`
	Exit   int               `json:"exit"`
	Stdout string            `json:"stdout"`
	Stderr string            `json:"stderr"`
}

func testdataPath() string {
	dir, err := os.Getwd()
	Expect(err).NotTo(HaveOccurred())
	return filepath.Join(dir, "testdata")
}

func fixtureDeps(overrides map[string]string) resolvelauncher.Deps {
	td := testdataPath()
	env := map[string]string{
		"SUPERVISOR_VAULT_CONFIG": filepath.Join(td, "vaults.json"),
		"SUPERVISOR_ROLE_MAP":     filepath.Join(td, "role-map.json"),
	}
	for key, value := range overrides {
		env[key] = strings.ReplaceAll(value, "<TESTDATA>", td)
	}
	deps := resolvelauncher.DefaultDeps()
	deps.Context = context.Background()
	deps.Getenv = func(key string) string { return env[key] }
	deps.VaultConfigs = func(context.Context) ([]pkg.Vault, bool) {
		raw, err := os.ReadFile(env["SUPERVISOR_VAULT_CONFIG"])
		if err != nil {
			return nil, false
		}
		raw = []byte(strings.ReplaceAll(string(raw), "<TESTDATA>", td))
		var vaults []pkg.Vault
		if err := json.Unmarshal(raw, &vaults); err != nil {
			return nil, false
		}
		return vaults, true
	}
	deps.VaultAPI = fixtureVaultAPI(td)
	return deps
}

// fixtureVaultAPI serves the fixture vault's pages as vault-api rows — the
// same pages the parity cases were captured against, projected the way the
// list endpoint serves them.
func fixtureVaultAPI(td string) *fakeVaultAPI {
	byKind := map[string][]pkg.VaultAPIRow{}
	vaultRoot := filepath.Join(td, "vault")
	for _, group := range []struct {
		kind string
		dirs []string
	}{
		{"topic", []string{"23 Topics"}},
		{"goal", []string{"24 Goals", "23 Goals"}},
		{"task", []string{"25 Tasks", "24 Tasks", "tasks"}},
	} {
		for _, dir := range group.dirs {
			entries, err := os.ReadDir(filepath.Join(vaultRoot, dir))
			if err != nil {
				continue
			}
			for _, entry := range entries {
				if !strings.HasSuffix(entry.Name(), ".md") {
					continue
				}
				raw, err := os.ReadFile(filepath.Join(vaultRoot, dir, entry.Name()))
				if err != nil {
					continue
				}
				scalars, sessions := fixturePageFields(string(raw))
				byKind[group.kind] = append(byKind[group.kind], pkg.VaultAPIRow{
					Vault:           "v",
					Title:           strings.TrimSuffix(entry.Name(), ".md"),
					Path:            dir + "/" + entry.Name(),
					SessionID:       scalars["claude_session_id"],
					MetricsSessions: sessions,
					Role:            scalars["role"],
					Launcher:        scalars["launcher"],
					ManagerLauncher: scalars["manager_launcher"],
				})
			}
		}
	}
	return &fakeVaultAPI{byKind: byKind}
}

// fixturePageFields reads a fixture page's frontmatter scalars and its
// metrics_sessions session ids. Test-only: the fixture vault is the input the
// fake vault-api serves.
func fixturePageFields(text string) (map[string]string, []string) {
	scalars := map[string]string{}
	sessions := []string{}
	normalised := strings.ReplaceAll(text, "\r\n", "\n")
	if !strings.HasPrefix(normalised, "---\n") {
		return scalars, sessions
	}
	rest := normalised[4:]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return scalars, sessions
	}
	for _, line := range strings.Split(rest[:end], "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "- session_id:") {
			value := strings.TrimSpace(strings.TrimPrefix(trimmed, "- session_id:"))
			value = strings.Trim(value, `"'`)
			if value != "" {
				sessions = append(sessions, value)
			}
			continue
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "-") {
			continue
		}
		idx := strings.Index(line, ":")
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		value := strings.TrimSpace(line[idx+1:])
		if comment := strings.Index(value, " #"); comment >= 0 {
			value = strings.TrimSpace(value[:comment])
		}
		value = strings.Trim(value, `"'`)
		if key != "" {
			scalars[key] = value
		}
	}
	return scalars, sessions
}

// fakeVaultAPI serves rows from an in-memory map, or returns err on every list.
type fakeVaultAPI struct {
	byKind map[string][]pkg.VaultAPIRow
	err    error
	calls  []string
}

func (f *fakeVaultAPI) List(ctx context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	return f.ListFields(ctx, kind, nil)
}

func (f *fakeVaultAPI) ListAll(ctx context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	return f.ListFields(ctx, kind, nil)
}

func (f *fakeVaultAPI) ListFields(
	_ context.Context,
	kind string,
	_ []string,
) ([]pkg.VaultAPIRow, error) {
	f.calls = append(f.calls, kind)
	if f.err != nil {
		return nil, f.err
	}
	return f.byKind[kind], nil
}

func (f *fakeVaultAPI) ListRunning(ctx context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	return f.ListFields(ctx, kind, nil)
}

func (f *fakeVaultAPI) Page(
	_ context.Context,
	_, _, _ string,
) (pkg.VaultAPIPage, error) {
	return pkg.VaultAPIPage{}, pkg.ErrVaultAPIUnavailable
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
		deps := fixtureDeps(c.Env)
		deps.Stdout = &stdout
		deps.Stderr = &stderr
		code := resolvelauncher.Main(argv, deps)
		Expect(code).To(Equal(c.Exit), "argv=%v", c.Argv)
		Expect(stdout.String()).To(Equal(strings.ReplaceAll(c.Stdout, "<TESTDATA>", td)), "argv=%v", c.Argv)
		Expect(stderr.String()).To(Equal(strings.ReplaceAll(c.Stderr, "<TESTDATA>", td)), "argv=%v", c.Argv)
	}
}

var _ = Describe("resolve-launcher", func() {
	It("matches the captured Python parity", func() {
		replayCases("python_parity.json")
	})

	It("matches the held-out Python golden", func() {
		replayCases("held_out.json")
	})
})

// tempVaultDeps builds a registered vault on disk (one task folder, one
// launcher script) wired to the given vault-api client.
func tempVaultDeps(
	client pkg.VaultAPIClient,
) (resolvelauncher.Deps, string, string, *bytes.Buffer, *bytes.Buffer) {
	base, err := os.MkdirTemp("", "resolvelauncher-*")
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(os.RemoveAll, base)
	vaultPath := filepath.Join(base, "vault")
	Expect(os.MkdirAll(filepath.Join(vaultPath, "25 Tasks"), 0o755)).To(Succeed())
	scriptPath := filepath.Join(base, "cc-private")
	Expect(os.WriteFile(scriptPath, []byte("#!/bin/sh\n"), 0o755)).To(Succeed())
	env := map[string]string{
		"SUPERVISOR_VAULT_CONFIG": "/tmp/present",
		"SUPERVISOR_ROLE_MAP":     filepath.Join(base, "missing-role-map.json"),
	}
	var stdout, stderr bytes.Buffer
	deps := resolvelauncher.DefaultDeps()
	deps.Context = context.Background()
	deps.Stdout = &stdout
	deps.Stderr = &stderr
	deps.Getenv = func(key string) string { return env[key] }
	deps.VaultConfigs = func(context.Context) ([]pkg.Vault, bool) {
		return []pkg.Vault{{Name: "v", Path: vaultPath, ClaudeScript: scriptPath}}, true
	}
	deps.VaultAPI = client
	return deps, vaultPath, scriptPath, &stdout, &stderr
}

var _ = Describe("vault-api rows", func() {
	It("takes the client's role over a disagreeing page on disk", func() {
		client := &fakeVaultAPI{byKind: map[string][]pkg.VaultAPIRow{"task": {{
			Vault: "v", Path: "25 Tasks/ClientRow.md", Title: "ClientRow",
			SessionID: "s1", Role: "agent",
		}}}}
		deps, vaultPath, scriptPath, stdout, stderr := tempVaultDeps(client)
		Expect(os.WriteFile(
			filepath.Join(vaultPath, "25 Tasks", "OnDiskRow.md"),
			[]byte("---\nclaude_session_id: s1\nrole: human\n---\nbody\n"),
			0o644,
		)).To(Succeed())
		code := resolvelauncher.Main([]string{"s1", "--cwd", vaultPath}, deps)
		Expect(code).To(Equal(0))
		Expect(stdout.String()).To(Equal(scriptPath + "\tvault\tagent\tpink\n"))
		Expect(stderr.String()).To(BeEmpty())
	})

	It("takes the client's manager_launcher over a disagreeing page on disk", func() {
		client := &fakeVaultAPI{byKind: map[string][]pkg.VaultAPIRow{"goal": {{
			Vault: "v", Path: "24 Goals/ManagerGoal.md", Title: "ManagerGoal",
			SessionID: "m1", ManagerLauncher: "cc-custom",
		}}}}
		deps, vaultPath, scriptPath, stdout, stderr := tempVaultDeps(client)
		Expect(os.MkdirAll(filepath.Join(vaultPath, "24 Goals"), 0o755)).To(Succeed())
		Expect(os.WriteFile(
			filepath.Join(vaultPath, "24 Goals", "ManagerGoal.md"),
			[]byte("---\nclaude_session_id: m1\nmanager_launcher: on-disk\n---\nbody\n"),
			0o644,
		)).To(Succeed())
		customLauncher := filepath.Join(filepath.Dir(scriptPath), "cc-custom")
		Expect(os.WriteFile(customLauncher, []byte("#!/bin/sh\n"), 0o755)).To(Succeed())
		code := resolvelauncher.Main([]string{"m1", "--cwd", vaultPath}, deps)
		Expect(code).To(Equal(0))
		Expect(stdout.String()).To(Equal(customLauncher + "\tsubject\tmanager\torange\n"))
		Expect(stderr.String()).To(BeEmpty())
	})

	It("gives a topic manager the pink chip and a goal manager orange", func() {
		client := &fakeVaultAPI{byKind: map[string][]pkg.VaultAPIRow{"topic": {{
			Vault: "v", Path: "23 Topics/ManagerTopic.md", Title: "ManagerTopic",
			SessionID: "t1", ManagerLauncher: "cc-custom",
		}}}}
		deps, vaultPath, scriptPath, stdout, stderr := tempVaultDeps(client)
		Expect(os.MkdirAll(filepath.Join(vaultPath, "23 Topics"), 0o755)).To(Succeed())
		customLauncher := filepath.Join(filepath.Dir(scriptPath), "cc-custom")
		Expect(os.WriteFile(customLauncher, []byte("#!/bin/sh\n"), 0o755)).To(Succeed())
		code := resolvelauncher.Main([]string{"t1", "--cwd", vaultPath}, deps)
		Expect(code).To(Equal(0))
		Expect(stdout.String()).To(Equal(customLauncher + "\tsubject\tmanager\tpink\n"))
		Expect(stderr.String()).To(BeEmpty())
	})

	It("matches a session recorded under metrics_sessions", func() {
		client := &fakeVaultAPI{byKind: map[string][]pkg.VaultAPIRow{"task": {{
			Vault: "v", Path: "25 Tasks/MetricsRow.md", Title: "MetricsRow",
			MetricsSessions: []string{"s9"}, Role: "human",
		}}}}
		deps, vaultPath, scriptPath, stdout, stderr := tempVaultDeps(client)
		code := resolvelauncher.Main([]string{"s9", "--cwd", vaultPath}, deps)
		Expect(code).To(Equal(0))
		Expect(stdout.String()).To(Equal(scriptPath + "\tvault\thuman\tcyan\n"))
		Expect(stderr.String()).To(BeEmpty())
	})

	It("fails closed when vault-api is unavailable", func() {
		client := &fakeVaultAPI{err: pkg.ErrVaultAPIUnavailable}
		deps, vaultPath, _, stdout, stderr := tempVaultDeps(client)
		code := resolvelauncher.Main([]string{"s1", "--cwd", vaultPath}, deps)
		Expect(code).To(Equal(1))
		Expect(stdout.String()).To(BeEmpty())
		Expect(stderr.String()).To(ContainSubstring("vault-api unavailable"))
	})

	It("answers the vault launcher on an empty row set for a registered vault", func() {
		client := &fakeVaultAPI{byKind: map[string][]pkg.VaultAPIRow{}}
		deps, vaultPath, scriptPath, stdout, stderr := tempVaultDeps(client)
		Expect(os.WriteFile(
			filepath.Join(vaultPath, "25 Tasks", "OnDiskRow.md"),
			[]byte("---\nclaude_session_id: s1\nrole: human\n---\nbody\n"),
			0o644,
		)).To(Succeed())
		code := resolvelauncher.Main([]string{"s1", "--cwd", vaultPath}, deps)
		Expect(code).To(Equal(0))
		Expect(stdout.String()).To(Equal(scriptPath + "\tvault\tagent\tpink\n"))
		Expect(stderr.String()).To(BeEmpty())
	})
})

var _ = Describe("Resolve", func() {
	const workerDefault, managerDefault = "cc-private-deepseek", "cc-manager-default"

	// A restart asks Resolve; an open asks ManagerLauncherResolveOwn. Both must
	// answer the same script, and it must be the expected one.
	DescribeTable("a restart runs the launcher an open would run",
		func(own, wantName, wantSource string) {
			client := &fakeVaultAPI{byKind: map[string][]pkg.VaultAPIRow{"goal": {{
				Vault: "v", Path: "24 Goals/G.md", Title: "G", SessionID: "m1", ManagerLauncher: own,
			}}}}
			deps, vaultPath, scriptPath, _, _ := tempVaultDeps(client)
			dir := filepath.Dir(scriptPath)
			for _, name := range []string{workerDefault, managerDefault, "cc-private-claude"} {
				Expect(os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0o755)).To(Succeed())
			}
			vault := pkg.Vault{
				Name: "v", Path: vaultPath, ClaudeScript: scriptPath,
				WorkerLauncher:  filepath.Join(dir, workerDefault),
				ManagerLauncher: filepath.Join(dir, managerDefault),
			}
			deps.VaultConfigs = func(context.Context) ([]pkg.Vault, bool) { return []pkg.Vault{vault}, true }

			restarted, source, err := resolvelauncher.Resolve(context.Background(), "m1", vaultPath, true, deps)
			Expect(err).NotTo(HaveOccurred())
			opened, _ := pkg.ManagerLauncherResolveOwn(vault.ManagerLauncher, own, "manager-default")
			Expect(restarted).To(Equal(filepath.Join(dir, wantName)))
			Expect(opened).To(Equal(filepath.Join(dir, wantName)))
			Expect(source).To(Equal(wantSource))
		},
		Entry("the page names one", "cc-private-claude", "cc-private-claude", "subject"),
		Entry("the page names none", "", managerDefault, "manager-default"),
	)

	DescribeTable("only the page that currently names the session decides",
		func(goals []pkg.VaultAPIRow, manager bool, wantName, wantSource string) {
			deps, vaultPath, scriptPath, _, _ := tempVaultDeps(
				&fakeVaultAPI{byKind: map[string][]pkg.VaultAPIRow{"goal": goals}})
			dir := filepath.Dir(scriptPath)
			for _, name := range []string{workerDefault, managerDefault, "cc-private-claude"} {
				Expect(os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0o755)).To(Succeed())
			}
			deps.VaultConfigs = func(context.Context) ([]pkg.Vault, bool) {
				return []pkg.Vault{{
					Name: "v", Path: vaultPath, ClaudeScript: scriptPath,
					WorkerLauncher:  filepath.Join(dir, workerDefault),
					ManagerLauncher: filepath.Join(dir, managerDefault),
				}}, true
			}
			launcher, source, err := resolvelauncher.Resolve(context.Background(), "m1", vaultPath, manager, deps)
			Expect(err).NotTo(HaveOccurred())
			Expect(launcher).To(Equal(filepath.Join(dir, wantName)))
			Expect(source).To(Equal(wantSource))
		},
		Entry("a manager without a page takes the manager default", nil, true, managerDefault, "manager-default"),
		Entry("a worker without a page takes the worker default", nil, false, workerDefault, "worker-default"),
		Entry("a worker in a goal's history stays a worker", []pkg.VaultAPIRow{
			{Vault: "v", Path: "24 Goals/A.md", Title: "A", MetricsSessions: []string{"m1"}, ManagerLauncher: "cc-private-claude"},
		}, false, workerDefault, "worker-default"),
		Entry("a manager in another goal's history follows its current page", []pkg.VaultAPIRow{
			{Vault: "v", Path: "24 Goals/A.md", Title: "A", MetricsSessions: []string{"m1"}},
			{Vault: "v", Path: "24 Goals/B.md", Title: "B", SessionID: "m1", ManagerLauncher: "cc-private-claude"},
		}, true, "cc-private-claude", "subject"),
	)

	It("returns the reason instead of a launcher when vault-api is unavailable", func() {
		deps, vaultPath, _, _, _ := tempVaultDeps(&fakeVaultAPI{err: pkg.ErrVaultAPIUnavailable})
		launcher, _, err := resolvelauncher.Resolve(context.Background(), "s1", vaultPath, true, deps)
		Expect(err).To(MatchError(ContainSubstring("vault-api unavailable")))
		Expect(launcher).To(BeEmpty())
	})
})
