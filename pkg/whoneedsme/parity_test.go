// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package whoneedsme_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/whoneedsme"
)

// parityRequest is one captured POST the retired script sent.
type parityRequest struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Body   string `json:"body"`
}

// parityStore is the wrapper response a case served.
type parityStore struct {
	Status int    `json:"status"`
	Body   string `json:"body"`
}

// parityCase is one captured run of the retired script.
type parityCase struct {
	Name     string            `json:"name"`
	Argv     []string          `json:"argv"`
	Env      map[string]string `json:"env"`
	Store    *parityStore      `json:"store"`
	Requests []parityRequest   `json:"requests"`
	Stdout   string            `json:"stdout"`
	Stderr   string            `json:"stderr"`
	Exit     int               `json:"exit"`
	HeldOut  bool              `json:"held_out"`
}

// parityFixture is the captured fixture file.
type parityFixture struct {
	Script             string       `json:"script"`
	ScriptBlob         string       `json:"script_blob"`
	SourceRevision     string       `json:"source_revision"`
	ReferenceRevisions []string     `json:"reference_revisions"`
	Cases              []parityCase `json:"cases"`
}

// parityEnvKeys are every environment key the port reads; each is cleared
// before a case so one case cannot leak into the next.
var parityEnvKeys = []string{
	"SUPERVISOR_WRAPPER_URL", "HOME", "PATH", "TZ", "LC_ALL",
	"PYTHONIOENCODING", "CLAUDE_WRAPPER_BIN",
}

func loadParityFixture() parityFixture {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers", "who_needs_me.json"))
	Expect(err).NotTo(HaveOccurred())
	var fixture parityFixture
	Expect(json.Unmarshal(body, &fixture)).To(Succeed())
	Expect(fixture.Cases).NotTo(BeEmpty())
	return fixture
}

// setParityEnv clears the port's env keys and applies the case's env.
func setParityEnv(env map[string]string, root, storeURL string) func() {
	saved := map[string]*string{}
	for _, key := range parityEnvKeys {
		if value, ok := os.LookupEnv(key); ok {
			copied := value
			saved[key] = &copied
		} else {
			saved[key] = nil
		}
		Expect(os.Unsetenv(key)).To(Succeed())
	}
	for key, value := range env {
		value = strings.ReplaceAll(value, "<ROOT>", root)
		value = strings.ReplaceAll(value, "<STORE>", storeURL)
		Expect(os.Setenv(key, value)).To(Succeed())
	}
	return func() {
		for key, value := range saved {
			if value == nil {
				_ = os.Unsetenv(key)
			} else {
				_ = os.Setenv(key, *value)
			}
		}
	}
}

// normalizeParityStderr scrubs the two recorded deviations: the interpreter-only
// transport cause in `jump-unreachable`, and argparse's multi-flag usage block.
func normalizeParityStderr(name, text string) string {
	if name == "jump-unreachable" {
		pattern := regexp.MustCompile(`(?m)^(❌ activate pane \S+ failed: ).*$`)
		return pattern.ReplaceAllString(text, "${1}<ERR>")
	}
	if strings.HasPrefix(name, "usage-") {
		lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
		return lines[len(lines)-1] + "\n"
	}
	return text
}

// expectedRequests returns a non-nil slice for comparison.
func expectedRequests(in []parityRequest) []parityRequest {
	if in == nil {
		return []parityRequest{}
	}
	return in
}

// runParityCase replays one captured case against the Go port.
func runParityCase(test parityCase) (string, string, int, []parityRequest) {
	root := GinkgoT().TempDir()
	shimDir := filepath.Join(root, "bin")
	Expect(os.MkdirAll(shimDir, 0o700)).To(Succeed())
	Expect(os.WriteFile(
		filepath.Join(shimDir, "claude-wrapper"),
		[]byte("#!/bin/sh\nexit 1\n"), 0o755,
	)).To(Succeed())
	requests := make([]parityRequest, 0)
	storeURL := ""
	if test.Store != nil {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			body, _ := io.ReadAll(request.Body)
			requests = append(requests, parityRequest{
				Method: request.Method,
				Path:   request.URL.Path,
				Body:   string(body),
			})
			writer.WriteHeader(test.Store.Status)
			_, _ = writer.Write([]byte(test.Store.Body))
		}))
		defer server.Close()
		storeURL = server.URL
	}
	restore := setParityEnv(test.Env, root, storeURL)
	defer restore()
	argv := make([]string, len(test.Argv))
	copy(argv, test.Argv)
	var stdout, stderr bytes.Buffer
	exit := whoneedsme.Run(context.Background(), argv, &stdout, &stderr)
	return stdout.String(), stderr.String(), exit, requests
}

var _ = Describe("who-needs-me parity", func() {
	It("matches every captured Python golden case", func() {
		fixture := loadParityFixture()
		Expect(fixture.ScriptBlob).To(Equal("2fe50491e44afccf46d684c200615ce942b5b6ed"))
		heldOut := 0
		for _, test := range fixture.Cases {
			if test.HeldOut {
				heldOut++
				continue
			}
			stdout, stderr, exit, requests := runParityCase(test)
			Expect(exit).To(Equal(test.Exit), test.Name+": exit")
			Expect(stdout).To(Equal(test.Stdout), test.Name+": stdout")
			Expect(normalizeParityStderr(test.Name, stderr)).To(
				Equal(normalizeParityStderr(test.Name, test.Stderr)), test.Name+": stderr")
			Expect(requests).To(Equal(expectedRequests(test.Requests)), test.Name+": requests")
		}
		Expect(heldOut).To(Equal(1), "exactly one held-out case")
	})

	It("matches the captured Python held-out case", func() {
		fixture := loadParityFixture()
		ran := 0
		for _, test := range fixture.Cases {
			if !test.HeldOut {
				continue
			}
			ran++
			stdout, stderr, exit, requests := runParityCase(test)
			Expect(exit).To(Equal(test.Exit), test.Name+": exit")
			Expect(stdout).To(Equal(test.Stdout), test.Name+": stdout")
			Expect(normalizeParityStderr(test.Name, stderr)).To(
				Equal(normalizeParityStderr(test.Name, test.Stderr)), test.Name+": stderr")
			Expect(requests).To(Equal(expectedRequests(test.Requests)), test.Name+": requests")
		}
		Expect(ran).To(Equal(1), "exactly one held-out case")
	})

	It("computes the answer from the request instead of a canned table", func() {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			switch request.URL.Path {
			case "/api/1.0/panes/3/activate":
				writer.WriteHeader(http.StatusOK)
			case "/api/1.0/panes/4/activate":
				writer.WriteHeader(http.StatusInternalServerError)
				_, _ = writer.Write([]byte("pane 4 is gone\n"))
			default:
				writer.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()
		Expect(os.Setenv("SUPERVISOR_WRAPPER_URL", server.URL)).To(Succeed())
		var outThree, errThree, outFour, errFour bytes.Buffer
		exitThree := whoneedsme.Run(context.Background(), []string{"--jump", "3"}, &outThree, &errThree)
		exitFour := whoneedsme.Run(context.Background(), []string{"--jump", "4"}, &outFour, &errFour)
		Expect(exitThree).To(Equal(0))
		Expect(errThree.String()).To(BeEmpty())
		Expect(exitFour).To(Equal(1))
		Expect(errFour.String()).To(Equal("❌ activate pane 4 answered 500: pane 4 is gone\n"))
		Expect(errThree.String()).NotTo(Equal(errFour.String()))
	})

	It("runs the built binary with the script moved aside and a failing interpreter shim on PATH", func() {
		binary := wrapperBinary()
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if request.URL.Path == "/api/1.0/panes/5/activate" {
				writer.WriteHeader(http.StatusOK)
				return
			}
			writer.WriteHeader(http.StatusNotFound)
			_, _ = writer.Write([]byte("pane 9 not found\n"))
		}))
		defer server.Close()

		root := GinkgoT().TempDir()
		shimDir := filepath.Join(root, "bin")
		Expect(os.MkdirAll(shimDir, 0o700)).To(Succeed())
		// The shim shadows the interpreter name the retired script ran under, so a
		// shell-out would fail loudly instead of passing.
		Expect(os.WriteFile(
			filepath.Join(shimDir, "python"+"3"),
			[]byte("#!/bin/sh\necho 'interpreter shim: must not run' >&2\nexit 99\n"), 0o755,
		)).To(Succeed())

		run := func(pane string) (string, string, int) {
			command := exec.Command(binary, "who-needs-me", "--jump", pane)
			command.Dir = root
			command.Env = []string{
				"PATH=" + shimDir + ":/usr/bin:/bin",
				"HOME=" + root,
				"SUPERVISOR_WRAPPER_URL=" + server.URL,
			}
			var stdout, stderr bytes.Buffer
			command.Stdout = &stdout
			command.Stderr = &stderr
			err := command.Run()
			exit := 0
			if exitErr, ok := err.(*exec.ExitError); ok {
				exit = exitErr.ExitCode()
			} else {
				Expect(err).NotTo(HaveOccurred())
			}
			return stdout.String(), stderr.String(), exit
		}

		stdout, stderr, exit := run("5")
		Expect(exit).To(Equal(0))
		Expect(stdout).To(BeEmpty())
		Expect(stderr).To(BeEmpty())

		stdout, stderr, exit = run("9")
		Expect(exit).To(Equal(1))
		Expect(stdout).To(BeEmpty())
		Expect(stderr).To(Equal("❌ activate pane 9 answered 404: pane 9 not found\n"))
	})

})

var (
	wrapperOnce   sync.Once
	wrapperPath   string
	wrapperErr    error
	wrapperFailed bool
)

// wrapperBinary returns the built claude-wrapper binary: the test target's
// CLAUDE_WRAPPER_BIN when set, otherwise one built from the repo root.
func wrapperBinary() string {
	if binary := os.Getenv("CLAUDE_WRAPPER_BIN"); binary != "" {
		return binary
	}
	wrapperOnce.Do(func() {
		wrapperPath = filepath.Join(os.TempDir(), fmt.Sprintf("claude-wrapper-who-needs-me-%d", os.Getpid()))
		build := exec.Command("go", "build", "-o", wrapperPath, ".")
		build.Dir = filepath.Join("..", "..")
		output, err := build.CombinedOutput()
		if err != nil {
			wrapperErr = fmt.Errorf("%w: %s", err, output)
			wrapperFailed = true
		}
	})
	if wrapperFailed {
		Fail("build claude-wrapper: " + wrapperErr.Error())
	}
	return wrapperPath
}
