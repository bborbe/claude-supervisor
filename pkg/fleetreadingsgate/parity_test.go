// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreadingsgate_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type fixtureFile struct {
	Shim  string        `json:"shim"`
	Cases []fixtureCase `json:"cases"`
}

type fixtureWrite struct {
	AfterStep int    `json:"after_step"`
	Path      string `json:"path"`
	Content   string `json:"content"`
}

type fixtureStep struct {
	Stdout string  `json:"stdout"`
	Stderr string  `json:"stderr"`
	Exit   int     `json:"exit"`
	Digest *string `json:"digest"`
}

type fixtureCase struct {
	Name            string            `json:"name"`
	Argv            [][]string        `json:"argv"`
	Env             map[string]string `json:"env"`
	Files           map[string]string `json:"files"`
	StateRel        string            `json:"state_rel"`
	WritesAfterStep []fixtureWrite    `json:"writes_after_step"`
	Steps           []fixtureStep     `json:"steps"`
}

func loadFixtureFile() fixtureFile {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fleetreadingsgate", "fixtures.json"))
	Expect(err).NotTo(HaveOccurred())
	var fixture fixtureFile
	Expect(json.Unmarshal(body, &fixture)).To(Succeed())
	Expect(fixture.Cases).NotTo(BeEmpty())
	return fixture
}

var (
	wrapperOnce sync.Once
	wrapperPath string
	errWrapper  error
)

// testWrapperBinary resolves the claude-wrapper binary once per test process: the one
// `make go-test` builds and exports through CLAUDE_WRAPPER_BIN, else one build from
// this tree. The same binary answers `fleet-readings-gate` and the child subcommands
// the shim delegates to.
func testWrapperBinary() string {
	wrapperOnce.Do(func() {
		if bin := os.Getenv("CLAUDE_WRAPPER_BIN"); bin != "" {
			if _, err := os.Stat(bin); err == nil {
				wrapperPath = bin
				return
			}
		}
		dir, err := os.MkdirTemp("", "claude-wrapper-test-")
		if err != nil {
			errWrapper = err
			return
		}
		target := filepath.Join(dir, "claude-wrapper")
		build := exec.Command("go", "build", "-o", target, ".")
		build.Dir = filepath.Join("..", "..")
		if out, err := build.CombinedOutput(); err != nil {
			errWrapper = &exec.ExitError{Stderr: out}
			return
		}
		wrapperPath = target
	})
	Expect(errWrapper).NotTo(HaveOccurred())
	return wrapperPath
}

func substitute(value, root, wrapper string) string {
	value = strings.ReplaceAll(value, "<ROOT>", root)
	return strings.ReplaceAll(value, "<REAL_WRAPPER>", wrapper)
}

func materialize(tc fixtureCase, fixture fixtureFile, root string) {
	for rel, content := range tc.Files {
		path := filepath.Join(root, rel)
		Expect(os.MkdirAll(filepath.Dir(path), 0o750)).To(Succeed())
		Expect(os.WriteFile(path, []byte(content), 0o644)).To(Succeed())
	}
	shimPath := filepath.Join(root, "bin", "claude-wrapper")
	Expect(os.MkdirAll(filepath.Dir(shimPath), 0o750)).To(Succeed())
	Expect(os.WriteFile(shimPath, []byte(fixture.Shim), 0o755)).To(Succeed())
	Expect(os.MkdirAll(filepath.Join(root, "home", ".claude", "sessions"), 0o750)).To(Succeed())
	Expect(os.MkdirAll(filepath.Join(root, "vault", "25 Tasks"), 0o750)).To(Succeed())
}

func buildEnv(tc fixtureCase, root, wrapper string) []string {
	env := make([]string, 0, len(tc.Env))
	for key, value := range tc.Env {
		env = append(env, key+"="+substitute(value, root, wrapper))
	}
	return env
}

func runStep(
	wrapper, root string,
	env []string,
	args []string,
) (string, string, int) {
	command := exec.Command(wrapper, append([]string{"fleet-readings-gate"}, args...)...) //nolint:gosec // fixed test binary
	command.Dir = root
	command.Env = env
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	exit := 0
	if err != nil {
		var exitErr *exec.ExitError
		if ok := asExitError(err, &exitErr); ok {
			exit = exitErr.ExitCode()
		} else {
			exit = -1
		}
	}
	return stdout.String(), stderr.String(), exit
}

func asExitError(err error, target **exec.ExitError) bool {
	exitErr, ok := err.(*exec.ExitError) //nolint:errorlint // direct type check matches exec.Command
	if !ok {
		return false
	}
	*target = exitErr
	return true
}

// compareStep is the parity assertion in one place, so the positive control can feed
// it a one-byte-mutated expectation and watch the same comparison fail.
func compareStep(step fixtureStep, stdout, stderr string, exit int) error {
	if stdout != step.Stdout {
		return &mismatchError{field: "stdout", want: step.Stdout, got: stdout}
	}
	if stderr != step.Stderr {
		return &mismatchError{field: "stderr", want: step.Stderr, got: stderr}
	}
	if exit != step.Exit {
		return &mismatchError{field: "exit", want: step.Exit, got: exit}
	}
	return nil
}

type mismatchError struct {
	field string
	want  any
	got   any
}

func (e *mismatchError) Error() string {
	return e.field + " mismatch"
}

func readDigest(root, stateRel string) *string {
	for _, suffix := range []string{".pending", ""} {
		path := filepath.Join(root, stateRel+suffix)
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var data map[string]any
		if err := json.Unmarshal(raw, &data); err != nil {
			continue
		}
		if digest, ok := data["digest"].(string); ok && digest != "" {
			return &digest
		}
	}
	return nil
}

var _ = Describe("fleet-readings-gate parity", func() {
	fixture := loadFixtureFile()
	wrapper := testWrapperBinary()

	for _, tc := range fixture.Cases {
		It("replays "+tc.Name+" byte-identically", func() {
			root := GinkgoT().TempDir()
			materialize(tc, fixture, root)
			env := buildEnv(tc, root, wrapper)
			digests := make([]string, len(tc.Steps))
			for index, step := range tc.Steps {
				args := make([]string, 0, len(tc.Argv[index]))
				for _, arg := range tc.Argv[index] {
					args = append(args, substitute(arg, root, wrapper))
				}
				stdout, stderr, exit := runStep(wrapper, root, env, args)
				stdout = strings.ReplaceAll(stdout, root, "<ROOT>")
				stderr = strings.ReplaceAll(stderr, root, "<ROOT>")
				Expect(compareStep(step, stdout, stderr, exit)).To(Succeed(),
					"case %s step %d", tc.Name, index)
				if step.Digest != nil {
					got := readDigest(root, tc.StateRel)
					Expect(got).NotTo(BeNil(), "case %s step %d digest missing", tc.Name, index)
					Expect(*got).To(Equal(*step.Digest),
						"case %s step %d digest", tc.Name, index)
					digests[index] = *got
				}
				for _, write := range tc.WritesAfterStep {
					if write.AfterStep != index {
						continue
					}
					content := strings.ReplaceAll(write.Content, "<DIGEST>", digests[index])
					path := filepath.Join(root, write.Path)
					Expect(os.MkdirAll(filepath.Dir(path), 0o750)).To(Succeed())
					Expect(os.WriteFile(path, []byte(content), 0o644)).To(Succeed())
				}
			}
		})
	}

	It("fails when an expected stdout is mutated by one byte", func() {
		for _, tc := range fixture.Cases {
			if tc.Name != "first-run-change" {
				continue
			}
			mutated := tc.Steps[0]
			if len(mutated.Stdout) == 0 {
				continue
			}
			bytesOf := []byte(mutated.Stdout)
			bytesOf[len(bytesOf)-1] ^= 0x01
			mutated.Stdout = string(bytesOf)
			err := compareStep(mutated, tc.Steps[0].Stdout, tc.Steps[0].Stderr, tc.Steps[0].Exit)
			Expect(err).To(HaveOccurred())
			return
		}
		Fail("first-run-change fixture case not found")
	})
})
