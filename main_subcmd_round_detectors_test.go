// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/rounddetectors"
)

// Parity test for `round-detectors`, asserted against the fixture captured from
// the Python (`testdata/cmdhelpers/capture_batch40.py`) before deletion.

type roundDetectorsCase struct {
	Name         string              `json:"name"`
	HeldOut      bool                `json:"held_out"`
	Argv         []string            `json:"argv"`
	Stdin        string              `json:"stdin"`
	Files        map[string]string   `json:"files"`
	Ask          map[string]string   `json:"ask"`
	Managers     map[string][]string `json:"managers"`
	ResolveError *string             `json:"resolve_error"`
	Exit         int                 `json:"exit"`
	Stdout       string              `json:"stdout"`
	Stderr       string              `json:"stderr"`
}

var _ = ginkgo.Describe("round-detectors parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "round_detectors.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var cases []roundDetectorsCase
		gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
		envKeys := []string{"PROJECTS_DIR", "OPERATOR_ASK_CARD_BIN", "ASK_STUB_MAP", "ASK_SESSION", "ASK_VERDICT"}
		savedEnv := map[string]*string{}
		for _, key := range envKeys {
			if value, ok := os.LookupEnv(key); ok {
				v := value
				savedEnv[key] = &v
			} else {
				savedEnv[key] = nil
			}
		}
		defer func() {
			for _, key := range envKeys {
				if savedEnv[key] == nil {
					_ = os.Unsetenv(key)
				} else {
					_ = os.Setenv(key, *savedEnv[key])
				}
			}
		}()
		heldOut := 0
		for _, test := range cases {
			if test.HeldOut {
				heldOut++
				continue
			}
			root := ginkgo.GinkgoT().TempDir()
			for rel, content := range test.Files {
				path := filepath.Join(root, rel)
				gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(gomega.Succeed())
				gomega.Expect(os.WriteFile(path, []byte(content), 0o600)).To(gomega.Succeed())
			}
			askSession, askVerdict := "", ""
			for sid, verdict := range test.Ask {
				askSession, askVerdict = sid, verdict
			}
			stub := filepath.Join(root, "ask_stub.sh")
			stubText := "#!/bin/sh\nsid=\"\"\nwhile [ $# -gt 0 ]; do case \"$1\" in --session) sid=\"$2\"; shift 2;; *) shift;; esac; done\nif [ -n \"$ASK_SESSION\" ] && [ \"$sid\" != \"$ASK_SESSION\" ]; then exit 1; fi\nif [ -z \"$ASK_VERDICT\" ] || [ \"$ASK_VERDICT\" = FAIL ]; then exit 1; fi\nprintf '%s\\n' \"$ASK_VERDICT\"\n"
			gomega.Expect(os.WriteFile(stub, []byte(stubText), 0o700)).To(gomega.Succeed())
			projects := filepath.Join(root, "projects")
			gomega.Expect(os.Setenv("PROJECTS_DIR", projects)).To(gomega.Succeed())
			gomega.Expect(os.Setenv("OPERATOR_ASK_CARD_BIN", stub)).To(gomega.Succeed())
			gomega.Expect(os.Setenv("ASK_SESSION", askSession)).To(gomega.Succeed())
			gomega.Expect(os.Setenv("ASK_VERDICT", askVerdict)).To(gomega.Succeed())
			deps := rounddetectors.DefaultDeps()
			deps.ResolveMany = func(_ context.Context, titles []string) (map[string]rounddetectors.ManagerResult, error) {
				if test.ResolveError != nil {
					return nil, errors.New(*test.ResolveError)
				}
				if test.Managers == nil {
					return nil, nil
				}
				out := map[string]rounddetectors.ManagerResult{}
				for _, title := range titles {
					entry := test.Managers[title]
					if len(entry) == 2 {
						out[title] = rounddetectors.ManagerResult{Manager: entry[0], Source: entry[1]}
					} else {
						out[title] = rounddetectors.ManagerResult{Manager: "", Source: "chain"}
					}
				}
				return out, nil
			}
			var stdout, stderr bytes.Buffer
			exit := rounddetectors.RunWithDeps(context.Background(), test.Argv, strings.NewReader(test.Stdin), &stdout, &stderr, deps)
			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gomega.Expect(stdout.String()).To(gomega.Equal(test.Stdout), test.Name+": stdout")
			gomega.Expect(stderr.String()).To(gomega.Equal(test.Stderr), test.Name+": stderr")
		}
		gomega.Expect(heldOut).To(gomega.Equal(1), "exactly one held-out case")
	})
	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("round-detectors"))
	})
})
