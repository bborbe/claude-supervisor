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
	"path/filepath"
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
