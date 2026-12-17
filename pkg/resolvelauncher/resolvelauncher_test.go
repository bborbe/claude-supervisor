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
