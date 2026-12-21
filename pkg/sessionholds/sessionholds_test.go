// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionholds

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func TestSessionHolds(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "sessionholds suite")
}

// fixtureCase is one captured invocation: the declarative state it ran against,
// and the exit / stdout / stderr the Python produced.
type fixtureCase struct {
	Name   string       `json:"name"`
	Args   []string     `json:"args"`
	Exit   int          `json:"exit"`
	Stdout string       `json:"stdout"`
	Stderr string       `json:"stderr"`
	State  fixtureState `json:"state"`
}

type fixtureState struct {
	Holds    [][]string      `json:"holds"`
	StoreRaw *string         `json:"store_raw"`
	Registry [][]string      `json:"registry"`
	Live     []string        `json:"live"`
	RoleMap  json.RawMessage `json:"role_map"`
	Panes    json.RawMessage `json:"panes"`
}

// replay builds the same state the capture script built and runs the Go.
func replay(c fixtureCase) (int, string, string) {
	dir := ginkgo.GinkgoT().TempDir()
	deps := Deps{
		StorePath:   filepath.Join(dir, "session-holds.json"),
		LockPath:    filepath.Join(dir, "session-holds.json.lock"),
		RoleMapPath: filepath.Join(dir, "wezterm-role-map.json"),
		RegistryDir: filepath.Join(dir, "sessions"),
		Environ:     func(string) string { return "" },
	}
	gomega.Expect(os.MkdirAll(deps.RegistryDir, 0o750)).To(gomega.Succeed())

	switch {
	case c.State.StoreRaw != nil:
		gomega.Expect(os.WriteFile(deps.StorePath, []byte(*c.State.StoreRaw), 0o600)).To(gomega.Succeed())
	case c.State.Holds != nil:
		document := map[string]any{"version": 1, "holds": map[string]any{}}
		holds := document["holds"].(map[string]any)
		for _, entry := range c.State.Holds {
			holds[entry[0]] = map[string]any{
				"reason": entry[1], "held_at": entry[2], "held_by": "operator"}
		}
		raw, err := json.MarshalIndent(document, "", "  ")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(deps.StorePath, append(raw, '\n'), 0o600)).To(gomega.Succeed())
	}

	for index, entry := range c.State.Registry {
		body := fmt.Sprintf(`{"sessionId": %q, "name": %q}`, entry[0], entry[1])
		path := filepath.Join(deps.RegistryDir, fmt.Sprintf("%d.json", index))
		gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
	}

	if len(c.State.RoleMap) > 0 {
		gomega.Expect(os.WriteFile(deps.RoleMapPath, c.State.RoleMap, 0o600)).To(gomega.Succeed())
	}

	var panesSpec any
	if len(c.State.Panes) > 0 {
		gomega.Expect(json.Unmarshal(c.State.Panes, &panesSpec)).To(gomega.Succeed())
	}
	switch spec := panesSpec.(type) {
	case string:
		if spec == "failed" {
			deps.Panes = func(context.Context) ([]Pane, error) {
				return nil, os.ErrDeadlineExceeded
			}
		} else {
			deps.Panes = func(context.Context) ([]Pane, error) { return []Pane{}, nil }
		}
	case []any:
		panes := make([]Pane, 0, len(spec))
		for _, item := range spec {
			row, ok := item.(map[string]any)
			if !ok {
				continue
			}
			pane := Pane{Title: fmt.Sprint(row["title"])}
			if id, present := row["pane_id"]; present {
				pane.PaneID = fmt.Sprint(id)
			}
			if window, present := row["window_id"].(float64); present {
				value := int(window)
				pane.WindowID = &value
			}
			panes = append(panes, pane)
		}
		deps.Panes = func(context.Context) ([]Pane, error) { return panes, nil }
	default:
		deps.Panes = func(context.Context) ([]Pane, error) { return []Pane{}, nil }
	}

	if c.State.Live != nil {
		live := map[string]bool{}
		for _, sid := range c.State.Live {
			live[sid] = true
		}
		deps.LiveSessions = func(context.Context) (map[string]bool, error) { return live, nil }
	}

	out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
	code := RunCLI(context.Background(), deps, c.Args, out, errOut)
	return code, normalize(out.String(), dir), normalize(errOut.String(), dir)
}

// normalize mirrors the capture script's substitutions exactly.
func normalize(text, dir string) string {
	text = strings.ReplaceAll(text, dir, "<REGISTRY>")
	text = strings.ReplaceAll(text, "session-holds.py", "<CLI>")
	text = strings.ReplaceAll(text, "claude-wrapper session-holds", "<CLI>")
	text = timestamps.ReplaceAllString(text, "<TS>")
	return normalizeAges(text)
}

var timestamps = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ`)

// normalizeAges replaces an age token (`12m` / `4h` / `3d`) with `<AGE>`, requiring
// a boundary that is not alphanumeric or a dash — Go's regexp has no lookarounds,
// and a uuid fragment like `-11d` must not be rewritten.
func normalizeAges(text string) string {
	pattern := regexp.MustCompile(`\d+[mhd]`)
	var builder strings.Builder
	last := 0
	for _, match := range pattern.FindAllStringIndex(text, -1) {
		before := byte(' ')
		if match[0] > 0 {
			before = text[match[0]-1]
		}
		after := byte(' ')
		if match[1] < len(text) {
			after = text[match[1]]
		}
		if isWordByte(before) || isWordByte(after) {
			continue
		}
		builder.WriteString(text[last:match[0]])
		builder.WriteString("<AGE>")
		last = match[1]
	}
	builder.WriteString(text[last:])
	return builder.String()
}

func isWordByte(value byte) bool {
	switch {
	case value >= '0' && value <= '9':
		return true
	case value >= 'a' && value <= 'z':
		return true
	case value >= 'A' && value <= 'Z':
		return true
	case value == '-':
		return true
	default:
		return false
	}
}

var _ = ginkgo.Describe("session-holds parity", func() {
	ginkgo.It("matches every case captured from the Python", func() {
		raw, err := os.ReadFile("../../testdata/cmdhelpers/session_holds.json")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var document struct {
			Cases []fixtureCase `json:"cases"`
		}
		gomega.Expect(json.Unmarshal(raw, &document)).To(gomega.Succeed())
		gomega.Expect(document.Cases).NotTo(gomega.BeEmpty())
		for _, c := range document.Cases {
			code, stdout, stderr := replay(c)
			gomega.Expect(code).To(gomega.Equal(c.Exit), "exit for %s", c.Name)
			gomega.Expect(stdout).To(gomega.Equal(c.Stdout), "stdout for %s", c.Name)
			gomega.Expect(stderr).To(gomega.Equal(c.Stderr), "stderr for %s", c.Name)
		}
	})
})

var _ = ginkgo.Describe("the store's load-bearing properties", func() {
	const held = "aaaaaaaa-1111-2222-3333-444444444444"
	const dead = "dddddddd-1111-2222-3333-444444444444"

	depsFor := func(dir string) Deps {
		return Deps{
			StorePath:   filepath.Join(dir, "session-holds.json"),
			LockPath:    filepath.Join(dir, "session-holds.json.lock"),
			RoleMapPath: filepath.Join(dir, "role-map.json"),
			RegistryDir: filepath.Join(dir, "sessions"),
			Environ:     func(string) string { return "" },
			Panes:       func(context.Context) ([]Pane, error) { return []Pane{}, nil },
			LiveSessions: func(context.Context) (map[string]bool, error) {
				return map[string]bool{}, nil
			},
		}
	}

	run := func(deps Deps, argv ...string) (int, string) {
		out := &bytes.Buffer{}
		code := RunCLI(context.Background(), deps, argv, out, &bytes.Buffer{})
		return code, out.String()
	}

	ginkgo.It("never prunes a hold on a read", func() {
		dir := ginkgo.GinkgoT().TempDir()
		deps := depsFor(dir)
		code, _ := run(deps, "hold", dead, "--reason", "dead", "--by", "operator")
		gomega.Expect(code).To(gomega.Equal(ExitOK))
		run(deps, "list")
		run(deps, "is-held", dead)
		code, _ = run(deps, "is-held", dead)
		gomega.Expect(code).To(gomega.Equal(ExitOK))
	})

	ginkgo.It("keeps the original held_at on a re-hold", func() {
		dir := ginkgo.GinkgoT().TempDir()
		deps := depsFor(dir)
		run(deps, "hold", held, "--reason", "first")
		before := readStore(deps)["holds"].(map[string]any)[held].(map[string]any)["held_at"]
		run(deps, "hold", held, "--reason", "second")
		entry := readStore(deps)["holds"].(map[string]any)[held].(map[string]any)
		gomega.Expect(entry["held_at"]).To(gomega.Equal(before))
		gomega.Expect(entry["reason"]).To(gomega.Equal("second"))
	})

	ginkgo.It("leaves no temp file behind", func() {
		dir := ginkgo.GinkgoT().TempDir()
		deps := depsFor(dir)
		run(deps, "hold", held, "--reason", "x")
		entries, err := os.ReadDir(dir)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		for _, entry := range entries {
			gomega.Expect(entry.Name()).NotTo(gomega.ContainSubstring(".tmp."))
		}
	})

	ginkgo.It("refuses an unresolvable target without writing the store", func() {
		dir := ginkgo.GinkgoT().TempDir()
		deps := depsFor(dir)
		code, _ := run(deps, "hold", "not-a-uuid-and-not-a-pane", "--reason", "x")
		gomega.Expect(code).To(gomega.Equal(ExitBadTarget))
		_, err := os.Stat(deps.StorePath)
		gomega.Expect(os.IsNotExist(err)).To(gomega.BeTrue())
	})
})

var _ = ginkgo.Describe("the probe", func() {
	dir := func() (string, Deps) {
		root := ginkgo.GinkgoT().TempDir()
		return root, Deps{StorePath: filepath.Join(root, "session-holds.json")}
	}

	ginkgo.It("reports a healthy absent store", func() {
		_, deps := dir()
		gomega.Expect(Probe(context.Background(), deps)).To(gomega.Succeed())
		gomega.Expect(ActionLine(nil)).To(gomega.Equal("action=session-holds result=none"))
	})

	ginkgo.It("reports a corrupt store as an error", func() {
		root, deps := dir()
		gomega.Expect(os.WriteFile(deps.StorePath, []byte("{not json"), 0o600)).To(gomega.Succeed())
		err := Probe(context.Background(), deps)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(ActionLine(err)).To(gomega.HavePrefix("action=session-holds result=error"))
		gomega.Expect(root).NotTo(gomega.BeEmpty())
	})

	ginkgo.It("reports a wrong-shaped store as an error", func() {
		root, deps := dir()
		gomega.Expect(os.WriteFile(deps.StorePath,
			[]byte(`{"version": 1, "holds": ["not", "a", "dict"]}`), 0o600)).To(gomega.Succeed())
		gomega.Expect(Probe(context.Background(), deps)).To(gomega.HaveOccurred())
		gomega.Expect(root).NotTo(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("the legacy hold store fallback", func() {
	ginkgo.It("reads the pre-move store when the moved store does not exist", func() {
		dir := ginkgo.GinkgoT().TempDir()
		current := filepath.Join(dir, "new", "session-holds.json")
		legacy := filepath.Join(dir, "old", "session-holds.json")
		gomega.Expect(os.MkdirAll(filepath.Dir(legacy), 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(legacy,
			[]byte(`{"version":1,"holds":{"sid-1":{"reason":"operator park","held_at":"2026-12-01T00:00:00Z","held_by":"operator"}}}`),
			0o600)).To(gomega.Succeed())
		deps := Deps{StorePath: current, LegacyStorePath: legacy, Environ: func(string) string { return "" }}
		gomega.Expect(holdsOf(readStore(deps))).To(gomega.HaveKey("sid-1"))
		gomega.Expect(Probe(context.Background(), deps)).To(gomega.Succeed())
	})

	ginkgo.It("prefers the moved store when both exist", func() {
		dir := ginkgo.GinkgoT().TempDir()
		current := filepath.Join(dir, "new", "session-holds.json")
		legacy := filepath.Join(dir, "old", "session-holds.json")
		gomega.Expect(os.MkdirAll(filepath.Dir(current), 0o750)).To(gomega.Succeed())
		gomega.Expect(os.MkdirAll(filepath.Dir(legacy), 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(current,
			[]byte(`{"version":1,"holds":{"sid-new":{"reason":"moved","held_at":"2026-12-02T00:00:00Z","held_by":"operator"}}}`),
			0o600)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(legacy,
			[]byte(`{"version":1,"holds":{"sid-old":{"reason":"legacy","held_at":"2026-12-01T00:00:00Z","held_by":"operator"}}}`),
			0o600)).To(gomega.Succeed())
		deps := Deps{StorePath: current, LegacyStorePath: legacy, Environ: func(string) string { return "" }}
		holds := holdsOf(readStore(deps))
		gomega.Expect(holds).To(gomega.HaveKey("sid-new"))
		gomega.Expect(holds).NotTo(gomega.HaveKey("sid-old"))
	})

	ginkgo.It("ignores the legacy store when the path was explicitly overridden", func() {
		dir := ginkgo.GinkgoT().TempDir()
		current := filepath.Join(dir, "new", "session-holds.json")
		legacy := filepath.Join(dir, "old", "session-holds.json")
		gomega.Expect(os.MkdirAll(filepath.Dir(legacy), 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(legacy,
			[]byte(`{"version":1,"holds":{"sid-old":{"reason":"legacy","held_at":"2026-12-01T00:00:00Z","held_by":"operator"}}}`),
			0o600)).To(gomega.Succeed())
		deps := Deps{StorePath: current, Environ: func(string) string { return "" }}
		gomega.Expect(holdsOf(readStore(deps))).NotTo(gomega.HaveKey("sid-old"))
	})
})

var _ = ginkgo.Describe("the default hold store path", func() {
	ginkgo.It("tilde-expands XDG_STATE_HOME like the Python scripts", func() {
		home := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("HOME", home)
		ginkgo.GinkgoT().Setenv("XDG_STATE_HOME", "~/xdg")
		want := filepath.Join(home, "xdg", "claude-supervisor", "session-holds.json")
		gomega.Expect(defaultStorePath()).To(gomega.Equal(want))
	})
})

var _ = ginkgo.Describe("the pane listing", func() {
	ginkgo.It("reads the pane listing from the claude-wrapper pane route", func() {
		root := ginkgo.GinkgoT().TempDir()
		roleMap := filepath.Join(root, "role-map.json")
		gomega.Expect(os.WriteFile(roleMap, []byte(`{"Hold":{"window_id":2}}`), 0o600)).
			To(gomega.Succeed())

		requested := make(chan string, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requested <- r.Method + " " + r.URL.Path
			_, _ = w.Write([]byte(`{"panes":[{"window_id":2,"pane_id":83,"title":"hold"}]}`))
		}))
		defer srv.Close()
		ginkgo.GinkgoT().Setenv("SUPERVISOR_WRAPPER_URL", srv.URL)

		deps := Deps{
			StorePath:   filepath.Join(root, "session-holds.json"),
			LockPath:    filepath.Join(root, "session-holds.json.lock"),
			RoleMapPath: roleMap,
			RegistryDir: filepath.Join(root, "sessions"),
			Environ:     func(string) string { return "" },
		}
		out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
		code := RunCLI(context.Background(), deps, []string{"is-held", "83"}, out, errOut)
		gomega.Expect(code).To(gomega.Equal(ExitOK))
		gomega.Expect(out.String()).To(gomega.Equal(HoldWindowReason + "\n"))
		gomega.Expect(<-requested).To(gomega.Equal("GET /api/1.0/panes"))
	})

	ginkgo.It("reports a failed route read as an error, never an empty list", func() {
		root := ginkgo.GinkgoT().TempDir()
		roleMap := filepath.Join(root, "role-map.json")
		gomega.Expect(os.WriteFile(roleMap, []byte(`{"Hold":{"window_id":2}}`), 0o600)).
			To(gomega.Succeed())
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "mux wedged", http.StatusInternalServerError)
		}))
		defer srv.Close()
		ginkgo.GinkgoT().Setenv("SUPERVISOR_WRAPPER_URL", srv.URL)

		deps := Deps{
			StorePath:   filepath.Join(root, "session-holds.json"),
			LockPath:    filepath.Join(root, "session-holds.json.lock"),
			RoleMapPath: roleMap,
			RegistryDir: filepath.Join(root, "sessions"),
			Environ:     func(string) string { return "" },
		}
		out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
		code := RunCLI(context.Background(), deps, []string{"is-held", "83"}, out, errOut)
		gomega.Expect(code).To(gomega.Equal(ExitBadTarget))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("the WezTerm pane list could not be read"))
	})

	ginkgo.It("treats an absent wrapper daemon as no panes", func() {
		root := ginkgo.GinkgoT().TempDir()
		roleMap := filepath.Join(root, "role-map.json")
		gomega.Expect(os.WriteFile(roleMap, []byte(`{"Hold":{"window_id":2}}`), 0o600)).
			To(gomega.Succeed())
		ginkgo.GinkgoT().Setenv("SUPERVISOR_WRAPPER_URL", "http://127.0.0.1:1")

		deps := Deps{
			StorePath:   filepath.Join(root, "session-holds.json"),
			LockPath:    filepath.Join(root, "session-holds.json.lock"),
			RoleMapPath: roleMap,
			RegistryDir: filepath.Join(root, "sessions"),
			Environ:     func(string) string { return "" },
		}
		out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
		code := RunCLI(context.Background(), deps, []string{"is-held", "83"}, out, errOut)
		gomega.Expect(code).To(gomega.Equal(ExitNotHeld))
		gomega.Expect(errOut.String()).To(gomega.BeEmpty())
	})
})
