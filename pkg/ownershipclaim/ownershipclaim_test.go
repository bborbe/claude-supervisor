// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ownershipclaim

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fixtureCase is one captured Python run: argv, env, the seeded claims store,
// the registry session ids, and the Python's own exit code, stdout, stderr and
// resulting store (a `claimed_at` the case wrote is normalised to `<now>`).
type fixtureCase struct {
	Name        string            `json:"name"`
	Argv        []string          `json:"argv"`
	Env         map[string]string `json:"env"`
	ClaimsSeed  json.RawMessage   `json:"claims_seed"`
	Registry    []string          `json:"registry"`
	Exit        int               `json:"exit"`
	Stdout      string            `json:"stdout"`
	Stderr      string            `json:"stderr"`
	ClaimsAfter json.RawMessage   `json:"claims_after"`
}

// fixedNow is the clock the replay pins; capture normalised any claimed_at the
// Python wrote to `<now>`, and the replay normalises this value the same way.
var fixedNow = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

var _ = ginkgo.Describe("ownership-claim CLI parity", func() {
	fixtures := filepath.Join("testdata")

	readGolden := func() []fixtureCase {
		raw, err := os.ReadFile(filepath.Join(fixtures, "golden.jsonl"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		cases := make([]fixtureCase, 0)
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var c fixtureCase
			gomega.Expect(json.Unmarshal([]byte(line), &c)).To(gomega.Succeed())
			cases = append(cases, c)
		}
		return cases
	}

	readHeldOut := func() []fixtureCase {
		raw, err := os.ReadFile(filepath.Join(fixtures, "held_out.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var cases []fixtureCase
		gomega.Expect(json.Unmarshal(raw, &cases)).To(gomega.Succeed())
		return cases
	}

	ginkgo.It("matches the Python reference on every golden case", func() {
		cases := readGolden()
		gomega.Expect(cases).To(gomega.HaveLen(13))
		for _, c := range cases {
			stdout, stderr, exit, after := replayCase(c)
			gomega.Expect(exit).To(gomega.Equal(c.Exit), c.Name+" exit")
			gomega.Expect(stdout).To(gomega.Equal(c.Stdout), c.Name+" stdout")
			gomega.Expect(stderr).To(gomega.Equal(c.Stderr), c.Name+" stderr")
			gomega.Expect(after).To(gomega.Equal(decodeRaw(c.ClaimsAfter)), c.Name+" claims_after")
		}
	})

	ginkgo.It("matches the held-out Python cases not in the golden table", func() {
		cases := readHeldOut()
		gomega.Expect(cases).To(gomega.HaveLen(7))
		for _, c := range cases {
			stdout, stderr, exit, after := replayCase(c)
			gomega.Expect(exit).To(gomega.Equal(c.Exit), c.Name+" exit")
			gomega.Expect(stdout).To(gomega.Equal(c.Stdout), c.Name+" stdout")
			gomega.Expect(stderr).To(gomega.Equal(c.Stderr), c.Name+" stderr")
			gomega.Expect(after).To(gomega.Equal(decodeRaw(c.ClaimsAfter)), c.Name+" claims_after")
		}
	})
})

// replayCase seeds a temp store and registry from the fixture, runs the Go
// command with the pinned clock, and returns its output plus the normalised store.
func replayCase(c fixtureCase) (string, string, int, any) {
	tmp := ginkgo.GinkgoT().TempDir()
	claimsPath := filepath.Join(tmp, "state", "ownership-claims.json")
	if len(c.ClaimsSeed) > 0 && string(c.ClaimsSeed) != "null" {
		gomega.Expect(os.MkdirAll(filepath.Dir(claimsPath), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(claimsPath, c.ClaimsSeed, 0o644)).To(gomega.Succeed())
	}
	registryDir := filepath.Join(tmp, "home", ".claude", "sessions")
	if c.Registry != nil {
		gomega.Expect(os.MkdirAll(registryDir, 0o755)).To(gomega.Succeed())
		for _, sid := range c.Registry {
			body := `{"sessionId": "` + sid + `", "pid": 1}`
			gomega.Expect(os.WriteFile(filepath.Join(registryDir, sid+".json"),
				[]byte(body), 0o644)).To(gomega.Succeed())
		}
	}
	var out, errOut bytes.Buffer
	deps := Deps{
		ClaimsPath:  claimsPath,
		RegistryDir: registryDir,
		Getenv:      func(key string) string { return c.Env[key] },
		Now:         func() time.Time { return fixedNow },
		Stdout:      &out,
		Stderr:      &errOut,
	}
	code := Run(context.Background(), c.Argv, deps)
	var after any
	if raw, err := os.ReadFile(claimsPath); err == nil {
		gomega.Expect(json.Unmarshal(raw, &after)).To(gomega.Succeed())
		normaliseClaimedAt(after)
	}
	return out.String(), errOut.String(), code, after
}

// normaliseClaimedAt replaces a claimed_at written by this run with `<now>`.
func normaliseClaimedAt(after any) {
	obj, ok := after.(map[string]any)
	if !ok {
		return
	}
	claims, ok := obj["claims"].(map[string]any)
	if !ok {
		return
	}
	now := fixedNow.Format("2006-01-02T15:04:05Z")
	for _, value := range claims {
		entry, ok := value.(map[string]any)
		if !ok {
			continue
		}
		if entry["claimed_at"] == now {
			entry["claimed_at"] = "<now>"
		}
	}
}

func decodeRaw(raw json.RawMessage) any {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var out any
	gomega.Expect(json.Unmarshal(raw, &out)).To(gomega.Succeed())
	return out
}

var _ = ginkgo.Describe("usage errors and corrupt store", func() {
	newDeps := func() (Deps, *bytes.Buffer, *bytes.Buffer) {
		tmp := ginkgo.GinkgoT().TempDir()
		var out, errOut bytes.Buffer
		return Deps{
			ClaimsPath:  filepath.Join(tmp, "state", "ownership-claims.json"),
			RegistryDir: filepath.Join(tmp, "home", ".claude", "sessions"),
			Getenv:      func(string) string { return "" },
			Now:         func() time.Time { return fixedNow },
			Stdout:      &out,
			Stderr:      &errOut,
		}, &out, &errOut
	}

	ginkgo.It("exits 2 with no subcommand", func() {
		deps, _, errOut := newDeps()
		gomega.Expect(Run(context.Background(), nil, deps)).To(gomega.Equal(ExitUsage))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("usage: ownership-claim"))
	})

	ginkgo.It("exits 2 on an unknown subcommand", func() {
		deps, _, _ := newDeps()
		gomega.Expect(Run(context.Background(), []string{"bogus"}, deps)).To(gomega.Equal(ExitUsage))
	})

	ginkgo.It("exits 2 when a flag is missing its value and the next token is a flag", func() {
		deps, out, _ := newDeps()
		gomega.Expect(Run(context.Background(), []string{"claim", "--session", "--manager", "m1"}, deps)).
			To(gomega.Equal(ExitUsage))
		gomega.Expect(out.String()).To(gomega.BeEmpty())
	})

	ginkgo.It("exits 2 on an unknown flag", func() {
		deps, _, _ := newDeps()
		gomega.Expect(Run(context.Background(), []string{"claim", "--session", "s1", "--bogus", "x"}, deps)).
			To(gomega.Equal(ExitUsage))
	})

	ginkgo.It("treats a corrupt store as empty and claims", func() {
		deps, out, _ := newDeps()
		gomega.Expect(os.MkdirAll(filepath.Dir(deps.ClaimsPath), 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(deps.ClaimsPath, []byte("{not json"), 0o600)).To(gomega.Succeed())
		gomega.Expect(Run(context.Background(), []string{"claim", "--session", "s1", "--manager", "m1"}, deps)).
			To(gomega.Equal(ExitOK))
		gomega.Expect(out.String()).To(gomega.Equal("claimed s1\n"))
	})
})

var _ = ginkgo.Describe("store robustness", func() {
	newDeps := func() (Deps, *bytes.Buffer, *bytes.Buffer) {
		tmp := ginkgo.GinkgoT().TempDir()
		var out, errOut bytes.Buffer
		return Deps{
			ClaimsPath:  filepath.Join(tmp, "state", "ownership-claims.json"),
			RegistryDir: filepath.Join(tmp, "home", ".claude", "sessions"),
			Getenv:      func(string) string { return "" },
			Now:         func() time.Time { return fixedNow },
			Stdout:      &out,
			Stderr:      &errOut,
		}, &out, &errOut
	}

	ginkgo.It("writes non-ASCII values as \\uXXXX escapes like Python's json.dump", func() {
		deps, _, _ := newDeps()
		gomega.Expect(Run(context.Background(),
			[]string{"claim", "--session", "s1", "--manager", "m1", "--note", "grüße"}, deps)).
			To(gomega.Equal(ExitOK))
		raw, err := os.ReadFile(deps.ClaimsPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(raw)).To(gomega.ContainSubstring(`gr\u00fc\u00dfe`))
	})

	ginkgo.It("treats a store with trailing data as corrupt and claims over it", func() {
		deps, out, _ := newDeps()
		gomega.Expect(os.MkdirAll(filepath.Dir(deps.ClaimsPath), 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(deps.ClaimsPath,
			[]byte(`{"version":1,"claims":{}} trailing`), 0o600)).To(gomega.Succeed())
		gomega.Expect(Run(context.Background(),
			[]string{"claim", "--session", "s1", "--manager", "m1"}, deps)).To(gomega.Equal(ExitOK))
		gomega.Expect(out.String()).To(gomega.Equal("claimed s1\n"))
	})

	ginkgo.It("release and list treat a corrupt store as empty", func() {
		deps, out, _ := newDeps()
		gomega.Expect(os.MkdirAll(filepath.Dir(deps.ClaimsPath), 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(deps.ClaimsPath, []byte("{not json"), 0o600)).To(gomega.Succeed())
		gomega.Expect(Run(context.Background(),
			[]string{"release", "--session", "s1"}, deps)).To(gomega.Equal(ExitOK))
		gomega.Expect(out.String()).To(gomega.Equal("no claim for s1\n"))
		out.Reset()
		gomega.Expect(Run(context.Background(), []string{"list"}, deps)).To(gomega.Equal(ExitOK))
		gomega.Expect(out.String()).To(gomega.Equal("ownership-claims: no open claims\n"))
	})

	ginkgo.It("serialises concurrent claims without losing one", func() {
		deps, _, _ := newDeps()
		var wg sync.WaitGroup
		codes := make([]int, 4)
		for i := range codes {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				var out, errOut bytes.Buffer
				d := deps
				d.Stdout = &out
				d.Stderr = &errOut
				codes[i] = Run(context.Background(), []string{
					"claim", "--session", fmt.Sprintf("s%d", i), "--manager", "m1",
				}, d)
			}(i)
		}
		wg.Wait()
		for _, code := range codes {
			gomega.Expect(code).To(gomega.Equal(ExitOK))
		}
		raw, err := os.ReadFile(deps.ClaimsPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var data map[string]any
		gomega.Expect(json.Unmarshal(raw, &data)).To(gomega.Succeed())
		claims, ok := data["claims"].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(claims).To(gomega.HaveLen(4))
	})

	ginkgo.It("resolves an empty ClaimsPath from SUPERVISOR_OWNERSHIP_CLAIMS", func() {
		tmp := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(tmp, "c.json")
		var out bytes.Buffer
		code := Run(context.Background(),
			[]string{"claim", "--session", "s1", "--manager", "m1"},
			Deps{
				RegistryDir: filepath.Join(tmp, "sessions"),
				Getenv: func(key string) string {
					if key == "SUPERVISOR_OWNERSHIP_CLAIMS" {
						return path
					}
					return ""
				},
				Now:    func() time.Time { return fixedNow },
				Stdout: &out,
				Stderr: io.Discard,
			})
		gomega.Expect(code).To(gomega.Equal(ExitOK))
		gomega.Expect(out.String()).To(gomega.Equal("claimed s1\n"))
		_, err := os.Stat(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})
})
