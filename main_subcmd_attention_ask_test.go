// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// attentionAskCase is one row of `testdata/attentionaskpost/inputs/fixtures.json`.
type attentionAskCase struct {
	Name   string            `json:"name"`
	Argv   []string          `json:"argv"`
	Env    map[string]string `json:"env"`
	Stdout string            `json:"stdout"`
	Stderr string            `json:"stderr"`
	Exit   int               `json:"exit"`
}

// attentionAskExitCodeOnlyCases are the argument-parser rows. Go's `flag` package
// cannot reproduce Python argparse's usage text, so parity here is the exit code alone.
var attentionAskExitCodeOnlyCases = map[string]bool{
	"no-args":              true,
	"missing-payload":      true,
	"mechanism-permission": true,
}

func loadAttentionAskCases() []attentionAskCase {
	body, err := os.ReadFile(filepath.Join("testdata", "attentionaskpost", "inputs", "fixtures.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []attentionAskCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// captureAttentionAsk runs fn with both streams redirected and returns what each
// printed together with its exit code.
func captureAttentionAsk(fn func() int) (string, string, int) {
	outRead, outWrite, err := os.Pipe()
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	errRead, errWrite, err := os.Pipe()
	gomega.Expect(err).NotTo(gomega.HaveOccurred())

	originalOut, originalErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outWrite, errWrite

	// One reader per pipe: a single goroutine reading them in sequence deadlocks once
	// the stream it is not reading fills its buffer.
	var stdout, stderr strings.Builder
	outDone := make(chan struct{})
	errDone := make(chan struct{})
	go func() {
		body, _ := io.ReadAll(outRead)
		stdout.Write(body)
		close(outDone)
	}()
	go func() {
		body, _ := io.ReadAll(errRead)
		stderr.Write(body)
		close(errDone)
	}()

	code := fn()

	os.Stdout, os.Stderr = originalOut, originalErr
	gomega.Expect(outWrite.Close()).To(gomega.Succeed())
	gomega.Expect(errWrite.Close()).To(gomega.Succeed())
	<-outDone
	<-errDone
	return stdout.String(), stderr.String(), code
}

var _ = ginkgo.Describe("attention-ask subcommand", func() {
	ginkgo.It("is registered", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("attention-ask"))
	})

	// The registry boundary: a rename here would orphan the subcommand silently.
	// ⚠️ `dispatchSubcommand` indexes argv[1] of the FULL argv (argv[0] is the binary).
	ginkgo.It("dispatches through dispatchSubcommand", func() {
		code, handled := dispatchSubcommand([]string{"claude-wrapper", "attention-ask", "post"})
		gomega.Expect(handled).To(gomega.BeTrue())
		gomega.Expect(code).To(gomega.Equal(attentionAskPostExitRefused))
	})

	ginkgo.It("replays every captured slice-1 case", func() {
		// The capture ran with CLAUDE_CODE_SESSION_ID absent and a disposable state dir;
		// reproduce that env so `no-producer-no-session` refuses as captured.
		ginkgo.GinkgoT().Setenv("CLAUDE_CODE_SESSION_ID", "")
		ginkgo.GinkgoT().Setenv("CLAUDE_SESSIONS_DIR", ginkgo.GinkgoT().TempDir())
		ginkgo.GinkgoT().Setenv("ATTENTION_STATE_DIR", ginkgo.GinkgoT().TempDir())
		cases := loadAttentionAskCases()
		replayed := 0
		for _, test := range cases {
			// Apply the case's own environment: `ttl-env-unparseable` only refuses
			// because the variable is set.
			for key, value := range test.Env {
				gomega.Expect(os.Setenv(key, value)).To(gomega.Succeed())
			}
			stdout, stderr, code := captureAttentionAsk(func() int {
				return runAttentionAsk(test.Argv)
			})
			for key := range test.Env {
				gomega.Expect(os.Unsetenv(key)).To(gomega.Succeed())
			}
			gomega.Expect(code).To(gomega.Equal(test.Exit),
				"case %q: exit code", test.Name)
			if attentionAskExitCodeOnlyCases[test.Name] {
				continue
			}
			gomega.Expect(stdout).To(gomega.Equal(test.Stdout),
				"case %q: stdout", test.Name)
			gomega.Expect(stderr).To(gomega.Equal(test.Stderr),
				"case %q: stderr", test.Name)
			replayed++
		}
		// Six script-level refusals must actually have been compared, not skipped:
		// nine captured cases minus the three argument-parser rows.
		gomega.Expect(replayed).To(gomega.Equal(6))
	})

	ginkgo.It("dispatches the poll verb in-process and refuses a non-store id with exit 2", func() {
		stdout, _, code := captureAttentionAsk(func() int {
			return runAttentionAsk([]string{"poll", "abc123"})
		})
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stdout).To(gomega.ContainSubstring("REFUSED: 'abc123' is not a store item id"))
	})

	ginkgo.It("posts an ack card through CmdPost and prints ITEM_ID and POLL", func() {
		var gotPath, gotAuth string
		var gotBody map[string]any
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			gotAuth = r.Header.Get("Authorization")
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"item_id":"0123456789abcdef0123456789abcdef"}`))
		}))
		defer server.Close()
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", server.URL)
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_TOKEN", "tok")
		ginkgo.GinkgoT().Setenv("ATTENTION_STATE_DIR", ginkgo.GinkgoT().TempDir())
		ginkgo.GinkgoT().Setenv("CLAUDE_SESSIONS_DIR", ginkgo.GinkgoT().TempDir())
		ginkgo.GinkgoT().Setenv("OBSIDIAN_DIR", ginkgo.GinkgoT().TempDir())
		ginkgo.GinkgoT().Setenv("CLAUDE_CODE_SESSION_ID", "")
		expiresAt := time.Now().UTC().Add(10 * time.Minute).Format(time.RFC3339)
		stdout, stderr, code := captureAttentionAsk(func() int {
			return runAttentionAsk([]string{
				"post", "--dedup-key", "fx-wire", "--payload", "p",
				"--producer-id", "fx-producer", "--mechanism", "ack",
				"--expires-at", expiresAt,
			})
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stderr).To(gomega.BeEmpty())
		gomega.Expect(stdout).To(gomega.Equal(
			"ITEM_ID: 0123456789abcdef0123456789abcdef\n" +
				"POLL: claude-wrapper attention-ask poll 0123456789abcdef0123456789abcdef\n"))
		gomega.Expect(gotPath).To(gomega.Equal("/api/1.0/attention"))
		gomega.Expect(gotAuth).To(gomega.Equal("Bearer tok"))
		gomega.Expect(gotBody["producer_id"]).To(gomega.Equal("fx-producer"))
		gomega.Expect(gotBody["answer_mechanism"]).To(gomega.Equal("ack"))
	})

	ginkgo.It("matches argparse presence and stray-argument rules", func() {
		// argparse `required=True` checks flag PRESENCE: an empty --dedup-key is
		// accepted and reaches the store (dead here → exit 1), while a missing flag
		// exits 2; a stray positional is an "unrecognized arguments" error (exit 2).
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", "http://127.0.0.1:9")
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_TIMEOUT", "1")
		ginkgo.GinkgoT().Setenv("ATTENTION_STATE_DIR", ginkgo.GinkgoT().TempDir())
		ginkgo.GinkgoT().Setenv("CLAUDE_SESSIONS_DIR", ginkgo.GinkgoT().TempDir())
		ginkgo.GinkgoT().Setenv("OBSIDIAN_DIR", ginkgo.GinkgoT().TempDir())
		ginkgo.GinkgoT().Setenv("CLAUDE_CODE_SESSION_ID", "")
		_, _, emptyKey := captureAttentionAsk(func() int {
			return runAttentionAsk([]string{
				"post", "--dedup-key", "", "--payload", "p", "--producer-id", "fx-producer",
			})
		})
		gomega.Expect(emptyKey).To(gomega.Equal(1))
		_, _, missingPayload := captureAttentionAsk(func() int {
			return runAttentionAsk([]string{"post", "--dedup-key", "k"})
		})
		gomega.Expect(missingPayload).To(gomega.Equal(2))
		_, _, stray := captureAttentionAsk(func() int {
			return runAttentionAsk([]string{
				"post", "--dedup-key", "k", "--payload", "p", "--producer-id", "fx-producer", "extra",
			})
		})
		gomega.Expect(stray).To(gomega.Equal(2))
	})
})
