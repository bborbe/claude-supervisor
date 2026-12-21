// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package goalcondition_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/goalcondition"
)

func TestGoalCondition(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Goal Condition Suite")
}

var fixedNow = time.Date(2026, time.December, 8, 18, 0, 0, 0, time.UTC)

// emitter builds an emitter over a captured clock and streams.
func emitter() (*goalcondition.Emitter, *bytes.Buffer, *bytes.Buffer) {
	out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
	return &goalcondition.Emitter{
		VaultCLI: func(string, string) ([]byte, error) { return []byte(`{}`), nil },
		Now:      func() time.Time { return fixedNow },
		Out:      out,
		Err:      errOut,
	}, out, errOut
}

// taskFile writes a task markdown file and returns its path.
func taskFile(body string) string {
	path := filepath.Join(ginkgo.GinkgoT().TempDir(), "Task.md")
	gomega.Expect(os.WriteFile(path, []byte(body), 0o644)).To(gomega.Succeed())
	return path
}

// typedRow returns a row seam answering with the given typed row.
func typedRow(row pkg.VaultAPIRow) goalcondition.Row {
	return func(context.Context, string, string) (pkg.VaultAPIRow, error) { return row, nil }
}

const twoCriteria = "---\nphase: execution\n---\n\n# Success Criteria\n\n- [ ] SC1: the thing works\n- [ ] second criterion\n\n# Definition of Done\n\n- [ ] done\n"

var _ = ginkgo.Describe("Run", func() {
	ginkgo.It("emits the full form with inlined criteria", func() {
		e, out, errOut := emitter()
		code := e.Run([]string{"--file", taskFile(twoCriteria), "--vault", "v"})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("form=full"))
		gomega.Expect(out.String()).To(gomega.ContainSubstring(`/goal Task "Task" (vault v) is finished.`))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("SC1 the thing works"))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("SC2 second criterion"))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("Status: completed"))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("40 turns have passed"))
	})

	ginkgo.It("falls back to compact when full exceeds the compact cap", func() {
		e, _, errOut := emitter()
		code := e.Run([]string{"--file", taskFile(twoCriteria), "--vault", "v", "--compact-at", "10"})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("form=compact"))
	})

	ginkgo.It("exits 1 when even the probe exceeds the cap", func() {
		e, _, errOut := emitter()
		code := e.Run([]string{"--file", taskFile(twoCriteria), "--vault", "v", "--max-chars", "5"})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("exceeds the cap"))
	})

	ginkgo.It("exits 3 when the task carries no Success Criteria", func() {
		e, _, _ := emitter()
		code := e.Run([]string{"--file", taskFile("---\nphase: execution\n---\n\n# Impact\n\nnone\n"), "--vault", "v"})
		gomega.Expect(code).To(gomega.Equal(3))
	})

	ginkgo.It("exits 4 for a headless row read from the typed vault-api row", func() {
		e, _, errOut := emitter()
		e.Row = typedRow(pkg.VaultAPIRow{Mode: "headless"})
		// The task file carries no mode/target frontmatter: only the typed row
		// can drive the exit code.
		code := e.Run([]string{"--file", taskFile(twoCriteria), "--vault", "v"})
		gomega.Expect(code).To(gomega.Equal(4))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("mode: headless"))
	})

	ginkgo.DescribeTable("exits 4 for a cluster target read from the typed vault-api row",
		func(target string) {
			e, _, errOut := emitter()
			e.Row = typedRow(pkg.VaultAPIRow{Target: target})
			code := e.Run([]string{"--file", taskFile(twoCriteria), "--vault", "v"})
			gomega.Expect(code).To(gomega.Equal(4))
			gomega.Expect(errOut.String()).To(gomega.ContainSubstring("target: " + target))
		},
		ginkgo.Entry("docker", "docker"),
		ginkgo.Entry("k8s", "k8s"),
		ginkgo.Entry("namespaced k8s", "k8s:prod"),
	)

	ginkgo.DescribeTable("exits 0 for a non-matching typed row",
		func(row pkg.VaultAPIRow) {
			e, _, _ := emitter()
			e.Row = typedRow(row)
			code := e.Run([]string{"--file", taskFile(twoCriteria), "--vault", "v"})
			gomega.Expect(code).To(gomega.Equal(0))
		},
		ginkgo.Entry("interactive mode", pkg.VaultAPIRow{Mode: "interactive"}),
		ginkgo.Entry("local target", pkg.VaultAPIRow{Target: "local"}),
		ginkgo.Entry("absent mode and target", pkg.VaultAPIRow{}),
	)

	ginkgo.It("reads the typed row by task name and vault", func() {
		e, _, _ := emitter()
		e.Row = func(_ context.Context, name, vault string) (pkg.VaultAPIRow, error) {
			gomega.Expect(name).To(gomega.Equal("Task"))
			gomega.Expect(vault).To(gomega.Equal("my-vault"))
			return pkg.VaultAPIRow{Mode: "headless"}, nil
		}
		gomega.Expect(e.Run([]string{"--file", taskFile(twoCriteria), "--vault", "my-vault"})).To(gomega.Equal(4))
	})

	ginkgo.It("exits 2 when the vault-api row read fails", func() {
		e, _, errOut := emitter()
		e.Row = func(context.Context, string, string) (pkg.VaultAPIRow, error) {
			return pkg.VaultAPIRow{}, errors.New("vault-api unavailable")
		}
		code := e.Run([]string{"--file", taskFile(twoCriteria), "--vault", "v"})
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("cannot read task row"))
	})

	ginkgo.It("exits 2 for an unreadable file", func() {
		e, _, _ := emitter()
		code := e.Run([]string{"--file", filepath.Join(ginkgo.GinkgoT().TempDir(), "missing.md"), "--vault", "v"})
		gomega.Expect(code).To(gomega.Equal(2))
	})

	ginkgo.It("exits 6 when --vault is missing", func() {
		e, _, _ := emitter()
		gomega.Expect(e.Run([]string{"--file", taskFile(twoCriteria)})).To(gomega.Equal(6))
	})

	ginkgo.It("numbers an implicit criterion above the highest explicit id", func() {
		e, out, _ := emitter()
		body := "---\n---\n\n# Success Criteria\n\n- [ ] SC3: third\n- [ ] unnamed\n"
		gomega.Expect(e.Run([]string{"--file", taskFile(body), "--vault", "v"})).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("SC4 unnamed"))
	})

	ginkgo.It("resolves a task through the injected vault-cli", func() {
		e, out, errOut := emitter()
		path := taskFile(twoCriteria)
		e.VaultCLI = func(name, vault string) ([]byte, error) {
			gomega.Expect(name).To(gomega.Equal("my task"))
			gomega.Expect(vault).To(gomega.Equal("my-vault"))
			return []byte(`{"file_path":"` + path + `"}`), nil
		}
		gomega.Expect(e.Run([]string{"--task", "my task", "--vault", "my-vault"})).To(gomega.Equal(0))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("form="))
		gomega.Expect(out.String()).To(gomega.HavePrefix("/goal "))
	})

	ginkgo.It("exits 2 when the vault-cli payload is not an object", func() {
		e, _, errOut := emitter()
		e.VaultCLI = func(string, string) ([]byte, error) { return []byte(`[]`), nil }
		gomega.Expect(e.Run([]string{"--task", "any", "--vault", "v"})).To(gomega.Equal(2))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("cannot resolve"))
	})

	ginkgo.It("exits 6 when a numeric flag does not parse", func() {
		e, _, _ := emitter()
		gomega.Expect(e.Run([]string{
			"--file", taskFile(twoCriteria), "--vault", "v", "--max-chars", "many",
		})).To(gomega.Equal(6))
	})

	ginkgo.It("counts characters, not bytes, against the cap", func() {
		e, out, errOut := emitter()
		body := "---\n---\n\n# Success Criteria\n\n- [ ] SC1: caf\u00e9 works\n"
		gomega.Expect(e.Run([]string{"--file", taskFile(body), "--vault", "v"})).To(gomega.Equal(0))
		// The fixed text carries em dashes, so the rune count is below the byte
		// count; the printed count is the rune count, matching Python's len.
		condition := strings.TrimSuffix(out.String(), "\n")
		gomega.Expect(utf8.RuneCountInString(condition)).NotTo(gomega.Equal(len(condition)))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring(
			"chars=" + strconv.Itoa(utf8.RuneCountInString(condition))))
	})
})

var _ = ginkgo.Describe("disk probe", func() {
	ginkgo.It("emits a scoped box probe naming the gating sections, not a whole-file grep", func() {
		e, out, _ := emitter()
		gomega.Expect(e.Run([]string{"--file", taskFile(twoCriteria), "--vault", "v"})).To(gomega.Equal(0))
		condition := out.String()
		gomega.Expect(condition).To(gomega.ContainSubstring("Success Criteria|Definition of Done|Completion Gate"))
		gomega.Expect(condition).To(gomega.ContainSubstring("# Success Criteria"))
		gomega.Expect(condition).To(gomega.ContainSubstring("# Definition of Done"))
		gomega.Expect(condition).To(gomega.ContainSubstring("# Completion Gate"))
		gomega.Expect(condition).NotTo(gomega.ContainSubstring("grep -cE"))
		// The shipped approval policy refuses `awk` (system() runs a shell), so the
		// probe must use an allowlisted command — jq is on the list, awk is not.
		gomega.Expect(condition).To(gomega.ContainSubstring("`jq -Rs "))
		gomega.Expect(condition).NotTo(gomega.ContainSubstring("awk "))
	})

	ginkgo.It("the emitted probe returns 0 on open tracking rows and 1 on an open gating box", func() {
		fixtures := []struct {
			name string
			body string
			want string
		}{
			{
				name: "fixture A: open # Tasks and # Progress rows, gating boxes ticked",
				body: "---\nstatus: completed\nphase: done\n---\n\n" +
					"# Success Criteria\n\n- [x] SC1: done\n\n" +
					"# Definition of Done\n\n- [x] dod\n\n" +
					"# Tasks\n\n- [ ] open task row\n\n" +
					"# Progress\n\n- [ ] open progress row\n",
				want: "0",
			},
			{
				name: "fixture B: one open Success Criteria box",
				body: "---\nstatus: in_progress\nphase: execution\n---\n\n" +
					"# Success Criteria\n\n- [ ] SC1: open\n\n" +
					"# Definition of Done\n\n- [x] dod\n",
				want: "1",
			},
			{
				name: "fixture T: one open Completion Gate box",
				body: "---\nstatus: in_progress\nphase: execution\n---\n\n" +
					"# Success Criteria\n\n- [x] sc\n\n" +
					"# Completion Gate\n\n- [ ] gate open\n\n" +
					"# Tasks\n\n- [ ] open task row\n",
				want: "1",
			},
			{
				name: "fixture C: one open Definition of Done box",
				body: "---\nstatus: in_progress\nphase: execution\n---\n\n" +
					"# Success Criteria\n\n- [x] sc\n\n" +
					"# Definition of Done\n\n- [ ] dod open\n",
				want: "1",
			},
			{
				name: "fixture D: one in-progress Success Criteria box",
				body: "---\nstatus: in_progress\nphase: execution\n---\n\n" +
					"# Success Criteria\n\n- [/] SC1: in progress\n\n" +
					"# Definition of Done\n\n- [x] dod\n",
				want: "1",
			},
			{
				name: "fixture A with CRLF line endings",
				body: "---\r\nstatus: completed\r\nphase: done\r\n---\r\n\r\n" +
					"# Success Criteria\r\n\r\n- [x] SC1: done\r\n\r\n" +
					"# Definition of Done\r\n\r\n- [x] dod\r\n\r\n" +
					"# Tasks\r\n\r\n- [ ] open task row\r\n\r\n" +
					"# Progress\r\n\r\n- [ ] open progress row\r\n",
				want: "0",
			},
			{
				name: "fixture B with CRLF line endings",
				body: "---\r\nstatus: in_progress\r\nphase: execution\r\n---\r\n\r\n" +
					"# Success Criteria\r\n\r\n- [ ] SC1: open\r\n\r\n" +
					"# Definition of Done\r\n\r\n- [x] dod\r\n",
				want: "1",
			},
		}
		for _, fixture := range fixtures {
			e, out, _ := emitter()
			gomega.Expect(e.Run([]string{"--file", taskFile(fixture.body), "--vault", "v"})).
				To(gomega.Equal(0), fixture.name)
			match := regexp.MustCompile("`(jq [^`]+)`").FindStringSubmatch(out.String())
			gomega.Expect(match).NotTo(gomega.BeNil(), fixture.name)
			output, err := exec.Command("sh", "-c", match[1]).CombinedOutput()
			gomega.Expect(err).NotTo(gomega.HaveOccurred(), fixture.name)
			gomega.Expect(strings.TrimSpace(string(output))).To(gomega.Equal(fixture.want), fixture.name)
		}
	})

	ginkgo.It("falls back to the whole-file count when the page has no gating heading", func() {
		pathA := taskFile(twoCriteria)
		e, out, _ := emitter()
		gomega.Expect(e.Run([]string{"--file", pathA, "--vault", "v"})).To(gomega.Equal(0))
		match := regexp.MustCompile("`(jq [^`]+)`").FindStringSubmatch(out.String())
		gomega.Expect(match).NotTo(gomega.BeNil())
		pathM := filepath.Join(ginkgo.GinkgoT().TempDir(), "M.md")
		body := "---\nstatus: in_progress\nphase: execution\n---\n\n# Tasks\n\n- [ ] open task row\n"
		gomega.Expect(os.WriteFile(pathM, []byte(body), 0o644)).To(gomega.Succeed())
		cmd := strings.Replace(match[1], pathA, pathM, 1)
		output, err := exec.Command("sh", "-c", cmd).CombinedOutput()
		gomega.Expect(err).NotTo(gomega.HaveOccurred(), string(output))
		gomega.Expect(strings.TrimSpace(string(output))).To(gomega.Equal("1"))
	})

	ginkgo.It("the emitted probe classifies as manager tier, never operator", func() {
		e, out, _ := emitter()
		gomega.Expect(e.Run([]string{"--file", taskFile(twoCriteria), "--vault", "v"})).To(gomega.Equal(0))
		match := regexp.MustCompile("`(jq [^`]+)`").FindStringSubmatch(out.String())
		gomega.Expect(match).NotTo(gomega.BeNil())
		binary := os.Getenv("CLAUDE_WRAPPER_BIN")
		if binary == "" {
			binary = "claude-wrapper"
		}
		cmd := exec.Command(binary, "permission-tier", "--tool", "Bash", "--input", "-")
		cmd.Stdin = strings.NewReader(match[1])
		output, err := cmd.CombinedOutput()
		gomega.Expect(err).NotTo(gomega.HaveOccurred(), string(output))
		var verdict struct {
			Tier string `json:"tier"`
		}
		gomega.Expect(json.Unmarshal(output, &verdict)).To(gomega.Succeed(), string(output))
		gomega.Expect(verdict.Tier).NotTo(gomega.Equal("operator"), string(output))
	})
})

var _ = ginkgo.Describe("vault-api row lookup", func() {
	// newEmitterFor serves rows from a fake vault-api and returns a real
	// NewEmitter wired to it, plus the query the server received.
	newEmitterFor := func(rows []pkg.VaultAPIRow, status int) (*goalcondition.Emitter, *bytes.Buffer, *bytes.Buffer, *url.Values) {
		query := &url.Values{}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			*query = r.URL.Query()
			if status != http.StatusOK {
				http.Error(w, "boom", status)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			gomega.Expect(json.NewEncoder(w).Encode(map[string]any{"items": rows})).To(gomega.Succeed())
		}))
		ginkgo.DeferCleanup(server.Close)
		ginkgo.GinkgoT().Setenv("VAULT_API_URL", server.URL+"/api/v1")
		out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
		e := goalcondition.NewEmitter(context.Background())
		e.Now = func() time.Time { return fixedNow }
		e.Out = out
		e.Err = errOut
		return e, out, errOut, query
	}

	ginkgo.It("resolves the row by title through vault-api and exits 4 for headless", func() {
		e, _, errOut, query := newEmitterFor([]pkg.VaultAPIRow{
			{Title: "Other", Mode: "interactive"},
			{Title: "Task", Mode: "headless"},
		}, http.StatusOK)
		code := e.Run([]string{"--file", taskFile(twoCriteria), "--vault", "/vaults/my-vault"})
		gomega.Expect(code).To(gomega.Equal(4))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("mode: headless"))
		gomega.Expect(query.Get("vault")).To(gomega.Equal("my-vault"))
		gomega.Expect(query.Get("fields")).To(gomega.Equal("title,mode,target"))
	})

	ginkgo.It("matches a title with surrounding whitespace", func() {
		e, _, _, _ := newEmitterFor([]pkg.VaultAPIRow{
			{Title: " Task ", Mode: "headless"},
		}, http.StatusOK)
		code := e.Run([]string{"--file", taskFile(twoCriteria), "--vault", "my-vault"})
		gomega.Expect(code).To(gomega.Equal(4))
	})

	ginkgo.It("fails closed when the index holds no row with that title", func() {
		e, _, errOut, _ := newEmitterFor([]pkg.VaultAPIRow{
			{Title: "Other", Mode: "interactive"},
		}, http.StatusOK)
		code := e.Run([]string{"--file", taskFile(twoCriteria), "--vault", "my-vault"})
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("no task row titled"))
	})

	ginkgo.It("fails closed when the vault-api read fails", func() {
		e, _, errOut, _ := newEmitterFor(nil, http.StatusInternalServerError)
		code := e.Run([]string{"--file", taskFile(twoCriteria), "--vault", "my-vault"})
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("cannot read task row"))
	})

	ginkgo.It("emits for a non-matching row", func() {
		e, out, _, _ := newEmitterFor([]pkg.VaultAPIRow{
			{Title: "Task", Mode: "interactive", Target: "local"},
		}, http.StatusOK)
		code := e.Run([]string{"--file", taskFile(twoCriteria), "--vault", "my-vault"})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.HavePrefix("/goal "))
	})
})
