// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerpredispatch"
)

type parityCase struct {
	Name       string             `json:"name"`
	Argv       []string           `json:"argv"`
	Env        map[string]string  `json:"env"`
	Stdin      string             `json:"stdin"`
	Files      map[string]string  `json:"files"`
	Dirs       []string           `json:"dirs"`
	Stdout     string             `json:"stdout"`
	Stderr     string             `json:"stderr"`
	Exit       int                `json:"exit"`
	After      map[string]string  `json:"after"`
	Mtimes     map[string]float64 `json:"mtimes"`
	StdinBlock bool               `json:"stdin_block"`
}

type parityDoc struct {
	Cases []parityCase `json:"cases"`
}

var parityEnvKeys = []string{
	"HOME", "TZ", "MANAGER_PREDISPATCH_STATE_DIR", "SWEEP_GATE_BASE",
}

var (
	parityISO       = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}[+-]\d{2}:\d{2}`)
	parityJSONErr   = regexp.MustCompile(`(?m)^(bucket sets must be JSON|verdicts must be JSON): .*$`)
	parityUnread    = regexp.MustCompile(`(?m)^UNREADABLE: (.*?): .*$`)
	parityCompareUn = regexp.MustCompile(`(?m)^(no staged tracked set to compare) \(.*\)$`)
	parityClassify  = regexp.MustCompile(`(?m)^(no staged tracked set to classify) \(.*\)$`)
	parityDeclared  = regexp.MustCompile(`(?m)^  declared membership unreadable \(.*\)$`)
	paritySnapUn    = regexp.MustCompile(`(?m)^(COMPARE unavailable — .* unreadable) \(.*\)$`)
	parityStoreUn   = regexp.MustCompile(`(?m)^(CONSISTENT store unreadable) \(.*\) — cannot compare$`)
	parityStagedUn  = regexp.MustCompile(`(?m)^(DIVERGENT staged classification unreadable) \(.*\)$`)
	parityCannot    = regexp.MustCompile(`(?m)^(note: cannot read .*) \(.*\) — every verdict name is stored as sent, unnormalised$`)
	parityRunbook   = regexp.MustCompile(`(?m)^(could not read the bucket declaration at .*): .*$`)
	parityWriter    = regexp.MustCompile(`"writer": "[^"]*"`)
	paritySince     = regexp.MustCompile(`"since": [-+0-9.eE]+`)
	// parityDeferred drops the Go-only `deferred` snapshot line: the Python
	// reference has no defer-date classification, so the captured goldens carry
	// no such key. The shared fields still compare byte-for-byte.
	parityDeferred = regexp.MustCompile(`,\n[ \t]*"deferred": (?:true|false)`)
	parityStateErr  = regexp.MustCompile(`(state parse error) \(.*\)`)
	parityStateRead = regexp.MustCompile(`(state unreadable) \(.*\)`)
	parityTrackedUn = regexp.MustCompile(`(fail-open: tracked set unreadable) \(.*\)`)
	parityBucketRd  = regexp.MustCompile(`(could not read bucket sets from [^:]*): .*`)
	// parityBucket is the Go-only per-task `bucket` field the loop snapshot
	// carries for the sweep reader's --bucket-delta verdict. The captured
	// Python cases predate it and write no classifier rows, so the field is
	// empty in every parity case and is scrubbed like the other Go-only
	// differences; the delta itself is covered by bucket_delta_test.go.
	parityBucket = regexp.MustCompile(`,\n\s*"bucket": ""`)
)

func scrubParity(text, root, realRoot string) string {
	text = strings.ReplaceAll(text, realRoot, "<ROOT>")
	text = strings.ReplaceAll(text, root, "<ROOT>")
	text = parityISO.ReplaceAllString(text, "<ISO>")
	text = parityJSONErr.ReplaceAllString(text, "$1: <ERR>")
	text = parityUnread.ReplaceAllString(text, "UNREADABLE: $1: <ERR>")
	text = parityCompareUn.ReplaceAllString(text, "$1 (<ERR>)")
	text = parityClassify.ReplaceAllString(text, "$1 (<ERR>)")
	text = parityDeclared.ReplaceAllString(text, "  declared membership unreadable (<ERR>)")
	text = paritySnapUn.ReplaceAllString(text, "$1 (<ERR>)")
	text = parityStoreUn.ReplaceAllString(text, "$1 (<ERR>) — cannot compare")
	text = parityStagedUn.ReplaceAllString(text, "$1 (<ERR>)")
	text = parityCannot.ReplaceAllString(text, "$1 (<ERR>) — every verdict name is stored as sent, unnormalised")
	text = parityRunbook.ReplaceAllString(text, "$1: <ERR>")
	text = parityWriter.ReplaceAllString(text, `"writer": "<WRITER>"`)
	text = paritySince.ReplaceAllString(text, `"since": <NUM>`)
	text = parityDeferred.ReplaceAllString(text, "")
	text = parityStateErr.ReplaceAllString(text, "$1 (<ERR>)")
	text = parityStateRead.ReplaceAllString(text, "$1 (<ERR>)")
	text = parityTrackedUn.ReplaceAllString(text, "$1 (<ERR>)")
	text = parityBucketRd.ReplaceAllString(text, "$1: <ERR>")
	text = parityBucket.ReplaceAllString(text, "")
	if strings.HasPrefix(text, "usage:") {
		return "<USAGE>"
	}
	return text
}

func setParityEnv(env map[string]string, root string) func() {
	saved := map[string]*string{}
	for _, key := range parityEnvKeys {
		if value, ok := os.LookupEnv(key); ok {
			copied := value
			saved[key] = &copied
		} else {
			saved[key] = nil
		}
	}
	defaults := map[string]string{
		"HOME":                          root,
		"TZ":                            "UTC",
		"MANAGER_PREDISPATCH_STATE_DIR": filepath.Join(root, "state"),
		"SWEEP_GATE_BASE":               filepath.Join(root, "sweep-gate-loop"),
	}
	for key, value := range defaults {
		Expect(os.Setenv(key, value)).To(Succeed())
	}
	for key, value := range env {
		Expect(os.Setenv(key, strings.ReplaceAll(value, "<ROOT>", root))).To(Succeed())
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

func containsArg(argv []string, want string) bool {
	for _, arg := range argv {
		if arg == want {
			return true
		}
	}
	return false
}

func stateTree(root string) map[string]string {
	out := map[string]string{}
	stateDir := filepath.Join(root, "state")
	_ = filepath.Walk(stateDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		body, readErr := os.ReadFile(path)
		Expect(readErr).NotTo(HaveOccurred())
		rel, relErr := filepath.Rel(root, path)
		Expect(relErr).NotTo(HaveOccurred())
		out[rel] = string(body)
		return nil
	})
	return out
}

var parityFixtureCounts = map[string]int{
	"manager_predispatch.json":      85,
	"manager_predispatch_gate.json": 36,
}

var _ = Describe("manager-predispatch parity", func() {
	for _, fixture := range []string{"manager_predispatch.json", "manager_predispatch_gate.json"} {
		It("matches every captured Python case in "+fixture, func() {
			body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers", fixture))
			Expect(err).NotTo(HaveOccurred())
			var doc parityDoc
			Expect(json.Unmarshal(body, &doc)).To(Succeed())
			Expect(doc.Cases).To(HaveLen(parityFixtureCounts[fixture]))

			for _, test := range doc.Cases {
				// --write-buckets no longer accepts a reader-typed classification
				// on stdin: it classifies through pkg/sweepgate for the subject.
				// The captured Python cases assert the retired stdin contract, so
				// they are skipped here; write_buckets_test.go covers the new
				// contract (classifier output, malformed/empty/stale refusals).
				if containsArg(test.Argv, "--write-buckets") {
					continue
				}
				root := GinkgoT().TempDir()
				realRoot, err := filepath.EvalSymlinks(root)
				Expect(err).NotTo(HaveOccurred())
				root = realRoot
				for _, rel := range test.Dirs {
					Expect(os.MkdirAll(filepath.Join(root, rel), 0o755)).To(Succeed())
				}
				for rel, content := range test.Files {
					path := filepath.Join(root, rel)
					Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(Succeed())
					Expect(os.WriteFile(path, []byte(strings.ReplaceAll(content, "<ROOT>", root)), 0o644)).To(Succeed())
				}
				for rel, epoch := range test.Mtimes {
					path := filepath.Join(root, rel)
					when := time.Unix(int64(epoch), 0)
					Expect(os.Chtimes(path, when, when)).To(Succeed())
				}
				restore := setParityEnv(test.Env, root)
				restoreVaultAPI := wireDiskVaultAPI(root)
				argv := make([]string, 0, len(test.Argv))
				for _, arg := range test.Argv {
					argv = append(argv, strings.ReplaceAll(arg, "<ROOT>", root))
				}
				var stdin io.Reader = strings.NewReader(strings.ReplaceAll(test.Stdin, "<ROOT>", root))
				var pipeWriter *io.PipeWriter
				if test.StdinBlock {
					reader, writer := io.Pipe()
					stdin = reader
					pipeWriter = writer
				}
				var stdout, stderr bytes.Buffer
				exit := managerpredispatch.Run(context.Background(), argv, stdin, &stdout, &stderr)
				if pipeWriter != nil {
					_ = pipeWriter.Close()
				}
				restore()
				restoreVaultAPI()

				Expect(exit).To(Equal(test.Exit), test.Name+": exit")
				Expect(scrubParity(stdout.String(), root, realRoot)).
					To(Equal(scrubParity(test.Stdout, root, realRoot)), test.Name+": stdout")
				Expect(scrubParity(stderr.String(), root, realRoot)).
					To(Equal(scrubParity(test.Stderr, root, realRoot)), test.Name+": stderr")

				actual := stateTree(root)
				expected := map[string]string{}
				for rel, content := range test.After {
					expected[rel] = scrubParity(content, root, realRoot)
				}
				actualKeys := make([]string, 0, len(actual))
				for rel := range actual {
					actualKeys = append(actualKeys, rel)
				}
				expectedKeys := make([]string, 0, len(expected))
				for rel := range expected {
					expectedKeys = append(expectedKeys, rel)
				}
				sort.Strings(actualKeys)
				sort.Strings(expectedKeys)
				Expect(actualKeys).To(Equal(expectedKeys), test.Name+": state file set")
				for _, rel := range expectedKeys {
					Expect(scrubParity(actual[rel], root, realRoot)).
						To(Equal(expected[rel]), test.Name+": state file "+rel)
				}
			}
		})
	}
})
