// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	stderrors "errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/fleetsessions"
)

// The CLI contracts the deleted Python carried and the Go verbs reproduce:
// `resolve-task-file`'s `<name>\t<path>` shape and its `--stdin` mode, and
// `task-standdown`'s `--dry-run` / `--session` verdicts.
//
// These exist because the Python cases that pinned them (`test_resolve_task_file.py`,
// `test_task_standdown.py`) drove the CLI through `subprocess` and could not be ported
// as leaf-function tests — deleting them without this left the contract unpinned.
var _ = ginkgo.Describe("the ported leaf subcommands", func() {
	run := func(fn func([]string, io.Writer, io.Writer) int, argv ...string) (string, int) {
		var out, errOut bytes.Buffer
		code := fn(argv, &out, &errOut)
		return out.String(), code
	}

	ginkgo.Describe("resolve-task-file", func() {
		// ⚠️ CI has no `vault-cli`, so the verb's own vault read fails there and these
		// specs went red on the PR while passing locally. Inject a fixed list: the
		// contract under test is the CLI SHAPE, not which vaults this host configures.
		ginkgo.BeforeEach(func() {
			previous := leafVaultRefs
			leafVaultRefs = func(context.Context) ([]pkg.VaultRef, error) {
				return []pkg.VaultRef{
					{Path: "/tmp/probe-vault", TasksDir: "25 Tasks", GoalsDir: "24 Goals"},
				}, nil
			}
			ginkgo.DeferCleanup(func() { leafVaultRefs = previous })
		})

		ginkgo.It("emits `<name>\\t<path>` per name, which is what `| cut -f2` reads", func() {
			out, code := run(runResolveTaskFile, "--tsv", "No Such Task xyzzy")
			// The Python returned 0 for "no resolution" — only a usage error was non-zero.
			// A non-zero here makes a mixed batch read as a failed call, and makes a
			// degraded read (UNKNOWN) indistinguishable from a missing page.
			gomega.Expect(code).To(gomega.Equal(0), "no resolution is not a failed call")
			gomega.Expect(out).To(gomega.Equal("No Such Task xyzzy\t\n"))
		})

		ginkgo.It("announces a degraded vault read as UNKNOWN on stdout, never a blank path", func() {
			previous := leafVaultRefs
			leafVaultRefs = func(context.Context) ([]pkg.VaultRef, error) {
				return nil, stderrors.New("vault-cli config list: boom")
			}
			ginkgo.DeferCleanup(func() { leafVaultRefs = previous })

			var out, errOut bytes.Buffer
			code := runResolveTaskFile([]string{"--tsv", "Some Task"}, &out, &errOut)

			gomega.Expect(code).To(gomega.Equal(0), "a degraded read is announced, not a failure exit")
			gomega.Expect(out.String()).To(gomega.Equal("Some Task\tUNKNOWN\n"),
				"a caller reading stdout alone must not see a blank path and render the row unowned")
			gomega.Expect(errOut.String()).To(gomega.ContainSubstring("DEGRADED"))
		})

		ginkgo.It("names every ambiguous candidate on stderr, one AMBIGUOUS line each", func() {
			root, err := os.MkdirTemp("", "leafport-ambiguous-")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			ginkgo.DeferCleanup(func() { gomega.Expect(os.RemoveAll(root)).To(gomega.Succeed()) })
			for _, rel := range []string{"vault-a/25 Tasks/Alpha.md", "vault-b/25 Tasks/Alpha.md"} {
				full := filepath.Join(root, rel)
				gomega.Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(gomega.Succeed())
				gomega.Expect(os.WriteFile(full, []byte("---\n---\n"), 0o600)).To(gomega.Succeed())
			}

			previous := leafVaultRefs
			leafVaultRefs = func(context.Context) ([]pkg.VaultRef, error) {
				return []pkg.VaultRef{
					{Path: filepath.Join(root, "vault-a"), TasksDir: "25 Tasks", GoalsDir: "24 Goals"},
					{Path: filepath.Join(root, "vault-b"), TasksDir: "25 Tasks", GoalsDir: "24 Goals"},
				}, nil
			}
			ginkgo.DeferCleanup(func() { leafVaultRefs = previous })

			var out, errOut bytes.Buffer
			code := runResolveTaskFile([]string{"Alpha", "--tsv"}, &out, &errOut)

			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal("Alpha\t\n"), "an ambiguity resolves nothing")
			gomega.Expect(errOut.String()).To(gomega.ContainSubstring(
				"AMBIGUOUS Alpha\t" + filepath.Join(root, "vault-a", "25 Tasks", "Alpha.md")))
			gomega.Expect(errOut.String()).To(gomega.ContainSubstring(
				"AMBIGUOUS Alpha\t" + filepath.Join(root, "vault-b", "25 Tasks", "Alpha.md")))
		})

		ginkgo.It("dedupes a vault listed twice, so a duplicate entry is not an ambiguity", func() {
			// `Resolve` reads two identical hits as a collision, so a config listing one
			// vault twice would resolve NOTHING in it — every session in that vault unowned.
			refs, err := vaultRefsFromConfig([]byte(`[
				{"path":"/tmp/vault-a","tasks_dir":"25 Tasks","goals_dir":"24 Goals"},
				{"path":"/tmp/vault-a","tasks_dir":"25 Tasks","goals_dir":"24 Goals"}
			]`))
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(refs).To(gomega.HaveLen(1))
		})

		ginkgo.It("skips a row that is not an object rather than taking the whole list away", func() {
			refs, err := vaultRefsFromConfig([]byte(`[
				"nonsense",
				{"path":"/tmp/vault-a","tasks_dir":"25 Tasks"}
			]`))
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(refs).To(gomega.HaveLen(1))
		})

		ginkgo.It("degrades rather than answering with an empty vault list", func() {
			// Zero vaults resolves every name to nothing, which reads as "owns no task".
			_, err := vaultRefsFromConfig([]byte(`[]`))
			gomega.Expect(err).To(gomega.HaveOccurred())
		})

		ginkgo.It("degrades on a payload that is not a list, and on malformed JSON", func() {
			for _, payload := range []string{`{"vaults":[]}`, `not json at all`} {
				_, err := vaultRefsFromConfig([]byte(payload))
				gomega.Expect(err).To(gomega.HaveOccurred(), "payload %q must degrade", payload)
			}
		})

		ginkgo.It("accepts the flag after the positional, the shape the docs use", func() {
			out, _ := run(runResolveTaskFile, "No Such Task xyzzy", "--tsv")
			gomega.Expect(out).To(gomega.Equal("No Such Task xyzzy\t\n"))
		})

		ginkgo.It("reads names from stdin with --stdin, one `<name>\\t<path>` line each", func() {
			// The sweep reader's form: every name on one stream, one call per round.
			previous := leafStdin
			leafStdin = strings.NewReader("No Such Task a\nNo Such Task b\n")
			defer func() { leafStdin = previous }()

			out, _ := run(runResolveTaskFile, "--stdin", "--tsv")
			gomega.Expect(out).To(gomega.ContainSubstring("No Such Task a\t"))
			gomega.Expect(out).To(gomega.ContainSubstring("No Such Task b\t"))
		})

		ginkgo.It("resolves a multi-name stdin batch through one index, task, goal, archive and prefix alike", func() {
			root, err := os.MkdirTemp("", "leafport-batch-")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			ginkgo.DeferCleanup(func() { gomega.Expect(os.RemoveAll(root)).To(gomega.Succeed()) })
			for _, rel := range []string{
				"vault-a/25 Tasks/Alpha.md",
				"vault-a/25 Tasks/archive/2026/12/01/Archived Task.md",
				"vault-a/25 Tasks/A Long Task Title That Needs The Prefix Tier.md",
				"vault-a/24 Goals/Goal One.md",
				"vault-b/25 Tasks/Delta.md",
			} {
				full := filepath.Join(root, rel)
				gomega.Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(gomega.Succeed())
				gomega.Expect(os.WriteFile(full, []byte("---\n---\n"), 0o600)).To(gomega.Succeed())
			}

			previous := leafVaultRefs
			leafVaultRefs = func(context.Context) ([]pkg.VaultRef, error) {
				return []pkg.VaultRef{
					{Path: filepath.Join(root, "vault-a"), TasksDir: "25 Tasks", GoalsDir: "24 Goals"},
					{Path: filepath.Join(root, "vault-b"), TasksDir: "25 Tasks", GoalsDir: "24 Goals"},
				}, nil
			}
			ginkgo.DeferCleanup(func() { leafVaultRefs = previous })
			previousStdin := leafStdin
			leafStdin = strings.NewReader(strings.Join([]string{
				"Alpha",
				"Goal One",
				"Archived Task",
				"A Long Task Title That Needs The Prefix",
				"Delta",
				"Missing Name",
			}, "\n") + "\n")
			ginkgo.DeferCleanup(func() { leafStdin = previousStdin })

			var out, errOut bytes.Buffer
			code := runResolveTaskFile([]string{"--stdin", "--tsv"}, &out, &errOut)

			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal(strings.Join([]string{
				"Alpha\t" + filepath.Join(root, "vault-a", "25 Tasks", "Alpha.md"),
				"Goal One\t" + filepath.Join(root, "vault-a", "24 Goals", "Goal One.md"),
				"Archived Task\t" + filepath.Join(root, "vault-a", "25 Tasks", "archive", "2026", "12", "01", "Archived Task.md"),
				"A Long Task Title That Needs The Prefix\t" + filepath.Join(root, "vault-a", "25 Tasks", "A Long Task Title That Needs The Prefix Tier.md"),
				"Delta\t" + filepath.Join(root, "vault-b", "25 Tasks", "Delta.md"),
				"Missing Name\t",
				"",
			}, "\n")))
			gomega.Expect(errOut.String()).To(gomega.ContainSubstring(`resolve-task-file: no page named "Missing Name"`))
		})

		ginkgo.It("emits one JSON object per name with --json, candidates included on ambiguity", func() {
			root, err := os.MkdirTemp("", "leafport-json-")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			ginkgo.DeferCleanup(func() { gomega.Expect(os.RemoveAll(root)).To(gomega.Succeed()) })
			for _, rel := range []string{
				"vault-a/25 Tasks/Alpha.md",
				"vault-b/25 Tasks/Alpha.md",
				"vault-a/24 Goals/Goal One.md",
			} {
				full := filepath.Join(root, rel)
				gomega.Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(gomega.Succeed())
				gomega.Expect(os.WriteFile(full, []byte("---\n---\n"), 0o600)).To(gomega.Succeed())
			}

			previous := leafVaultRefs
			leafVaultRefs = func(context.Context) ([]pkg.VaultRef, error) {
				return []pkg.VaultRef{
					{Path: filepath.Join(root, "vault-a"), TasksDir: "25 Tasks", GoalsDir: "24 Goals"},
					{Path: filepath.Join(root, "vault-b"), TasksDir: "25 Tasks", GoalsDir: "24 Goals"},
				}, nil
			}
			ginkgo.DeferCleanup(func() { leafVaultRefs = previous })
			previousStdin := leafStdin
			leafStdin = strings.NewReader("Alpha\nGoal One\nMissing Name\n")
			ginkgo.DeferCleanup(func() { leafStdin = previousStdin })

			var out, errOut bytes.Buffer
			code := runResolveTaskFile([]string{"--stdin", "--json"}, &out, &errOut)

			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal(strings.Join([]string{
				`{"path":"","candidates":["` + filepath.Join(root, "vault-a", "25 Tasks", "Alpha.md") + `","` + filepath.Join(root, "vault-b", "25 Tasks", "Alpha.md") + `"]}`,
				`{"path":"` + filepath.Join(root, "vault-a", "24 Goals", "Goal One.md") + `"}`,
				`{"path":""}`,
				"",
			}, "\n")))
		})

		ginkgo.It("refuses with a usage error when given no name at all", func() {
			previous := leafStdin
			leafStdin = strings.NewReader("")
			defer func() { leafStdin = previous }()

			_, code := run(runResolveTaskFile)
			gomega.Expect(code).To(gomega.Equal(2))
		})
	})

	ginkgo.Describe("task-standdown", func() {
		// A session path that finds no page asks the handed-off seam, whose real
		// implementation goes through the vault-api reader. Default it to "not handed
		// off" so no spec reaches a network call, and let the handed-off spec override.
		ginkgo.BeforeEach(func() {
			previous := leafHandedOff
			leafHandedOff = func(context.Context, string) (bool, error) { return false, nil }
			ginkgo.DeferCleanup(func() { leafHandedOff = previous })
			previousReader := leafFieldReader
			leafFieldReader = func(context.Context, string, string, string) (string, error) {
				return "", nil
			}
			ginkgo.DeferCleanup(func() { leafFieldReader = previousReader })
		})

		ginkgo.DescribeTable("--session says when the operator's flag keeps the row running",
			func(setBy, status, deferDate string, wantNote bool) {
				previousIndex := leafTaskIndex
				leafTaskIndex = func(context.Context) map[string]fleetsessions.TaskMeta {
					return map[string]fleetsessions.TaskMeta{
						"sess-1": {Path: "/v/25 Tasks/Alpha.md", Title: "Alpha"},
					}
				}
				ginkgo.DeferCleanup(func() { leafTaskIndex = previousIndex })
				var writes []string
				previousWriter := leafFieldWriter
				leafFieldWriter = func(
					_ context.Context, _, _, key, value string, _ bool,
				) (string, error) {
					writes = append(writes, key+"="+value)
					return "", nil
				}
				ginkgo.DeferCleanup(func() { leafFieldWriter = previousWriter })
				leafFieldReader = func(_ context.Context, _, key, _ string) (string, error) {
					return map[string]string{
						"flag": "true", "flag_set_by": setBy, "status": status, "defer_date": deferDate,
					}[key], nil
				}

				var out, errOut bytes.Buffer
				code := runTaskStanddown([]string{"--session", "sess-1"}, &out, &errOut)

				gomega.Expect(code).To(gomega.Equal(0))
				gomega.Expect(out.String()).To(gomega.Equal("stopped Alpha\n"))
				gomega.Expect(writes).To(gomega.Equal([]string{"running=false"}), "the flag is never written")
				gomega.Expect(strings.Contains(errOut.String(), "operator's flag keeps task")).
					To(gomega.Equal(wantNote))
			},
			ginkgo.Entry("operator flag", "operator", "in_progress", "", true),
			ginkgo.Entry("agent flag", "agent", "in_progress", "", false),
			ginkgo.Entry("operator flag on a finished task", "operator", "completed", "", false),
			ginkgo.Entry("operator flag on a held task", "operator", "hold", "", false),
			ginkgo.Entry("operator flag on a deferred task", "operator", "in_progress", "2999-01-01", false),
			ginkgo.Entry("operator flag on a task whose defer passed", "operator", "in_progress", "2020-01-01", true),
		)

		ginkgo.It("goal-standdown says when the operator's flag keeps the goal running", func() {
			previous := goalStanddownExec
			var writes []string
			goalStanddownExec = func(
				_ context.Context, _ time.Duration, _ string, args ...string,
			) (string, string, int, bool) {
				switch args[1] {
				case "list":
					return `[{"name":"Goal A"}]`, "", 0, true
				case "set":
					writes = append(writes, strings.Join(args[2:5], " "))
					return "", "", 0, true
				case "get":
					return map[string]string{
						"flag": "true\n", "flag_set_by": "operator\n", "status": "in_progress\n",
					}[args[3]], "", 0, true
				}
				return "", "", 1, true
			}
			ginkgo.DeferCleanup(func() { goalStanddownExec = previous })

			var out, errOut bytes.Buffer
			code := runGoalStanddown([]string{"--subject", "Goal A"}, &out, &errOut)

			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal("stopped\tGoal A\n"))
			gomega.Expect(writes).To(gomega.Equal([]string{"Goal A running false"}))
			gomega.Expect(errOut.String()).To(gomega.ContainSubstring("operator's flag keeps goal"))
		})

		ginkgo.It("--dry-run prints the reset-epoch path and writes nothing", func() {
			out, code := run(runTaskStanddown, "--subject", "a probe subject", "--dry-run", "--json")
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out).To(gomega.ContainSubstring(`"dry_run":true`))
			gomega.Expect(out).To(gomega.ContainSubstring("task--a-probe-subject.reset"))
			gomega.Expect(out).To(gomega.Not(gomega.ContainSubstring(`"slug"`)),
				"nothing was written, so there is no slug to name")
		})

		ginkgo.It("--session answers `no-task` for a session no page claims", func() {
			// `no-task` is the discriminator `/supervisor:stop` branches on, not a failure.
			out, code := run(runTaskStanddown, "--session", "00000000-0000-4000-8000-000000000000")
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out).To(gomega.Equal("no-task\n"))
		})

		ginkgo.It("keeps the value after a value-taking flag, whatever order it arrives in", func() {
			// `--subject x --json` must not put `--json` in front of `x`: that shipped once
			// and passed `--json` to manager-liveness as the subject.
			out, code := run(runTaskStanddown, "--subject", "a probe subject", "--dry-run")
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out).To(gomega.ContainSubstring("task--a-probe-subject.reset"))
		})

		// `--clear` is `task-standdown.py --clear`, which `commands/stop.md` still documents.
		// It was dropped when the verb was ported: the flag did not exist, so the documented
		// command failed with `flag provided but not defined: -clear`.
		ginkgo.It("--clear answers `no-task` for a name no page resolves", func() {
			previous := leafVaultRefs
			leafVaultRefs = func(context.Context) ([]pkg.VaultRef, error) {
				return []pkg.VaultRef{{Path: "/tmp/probe-vault", TasksDir: "25 Tasks"}}, nil
			}
			ginkgo.DeferCleanup(func() { leafVaultRefs = previous })

			out, code := run(runTaskStanddown, "--clear", "--subject", "no such task anywhere")
			gomega.Expect(code).To(gomega.Equal(1), "a refusal must not read as a release")
			gomega.Expect(out).To(gomega.Equal("no-task\t\n"))
		})

		ginkgo.It("--session clears `running` and writes no `stopped`/`stop_date` field", func() {
			// A stop writes only `running: false` — the key every current reader prefers.
			// No `stopped`/`stop_date` field is written.
			previousIndex := leafTaskIndex
			leafTaskIndex = func(context.Context) map[string]fleetsessions.TaskMeta {
				return map[string]fleetsessions.TaskMeta{
					"sess-1": {Path: "/v/25 Tasks/Alpha.md", Title: "Alpha"},
				}
			}
			ginkgo.DeferCleanup(func() { leafTaskIndex = previousIndex })

			var writes []string
			previousWriter := leafFieldWriter
			leafFieldWriter = func(
				_ context.Context, vault, title, key, value string, clear bool,
			) (string, error) {
				writes = append(writes, key+"="+value)
				return "", nil
			}
			ginkgo.DeferCleanup(func() { leafFieldWriter = previousWriter })

			out, code := run(runTaskStanddown, "--session", "sess-1")
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out).To(gomega.Equal("stopped Alpha\n"))
			gomega.Expect(writes).To(gomega.Equal([]string{"running=false"}))
		})

		ginkgo.It("--session leaves nothing behind when the `running` write fails", func() {
			previousIndex := leafTaskIndex
			leafTaskIndex = func(context.Context) map[string]fleetsessions.TaskMeta {
				return map[string]fleetsessions.TaskMeta{
					"sess-1": {Path: "/v/25 Tasks/Alpha.md", Title: "Alpha"},
				}
			}
			ginkgo.DeferCleanup(func() { leafTaskIndex = previousIndex })

			var writes []string
			previousWriter := leafFieldWriter
			leafFieldWriter = func(
				_ context.Context, vault, title, key, value string, clear bool,
			) (string, error) {
				writes = append(writes, key)
				return "vault-cli: boom", stderrors.New("write failed")
			}
			ginkgo.DeferCleanup(func() { leafFieldWriter = previousWriter })

			out, code := run(runTaskStanddown, "--session", "sess-1")
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(out).To(gomega.ContainSubstring("cannot-tell"))
			gomega.Expect(writes).To(gomega.Equal([]string{"running"}),
				"the operative key goes first, so a failure leaves nothing behind")
		})

		ginkgo.It("--session never writes `stopped` or `stop_date`", func() {
			previousIndex := leafTaskIndex
			leafTaskIndex = func(context.Context) map[string]fleetsessions.TaskMeta {
				return map[string]fleetsessions.TaskMeta{
					"sess-1": {Path: "/v/25 Tasks/Alpha.md", Title: "Alpha"},
				}
			}
			ginkgo.DeferCleanup(func() { leafTaskIndex = previousIndex })

			var writes []string
			previousWriter := leafFieldWriter
			leafFieldWriter = func(
				_ context.Context, vault, title, key, value string, clear bool,
			) (string, error) {
				writes = append(writes, key)
				return "", nil
			}
			ginkgo.DeferCleanup(func() { leafFieldWriter = previousWriter })

			out, code := run(runTaskStanddown, "--session", "sess-1")
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out).To(gomega.ContainSubstring("stopped"))
			gomega.Expect(writes).To(gomega.Equal([]string{"running"}))
		})

		ginkgo.It("--clear removes the state marker as well as the page fields", func() {
			// The Python case `test_clear_also_removes_the_state_marker`: a page released
			// but still carrying `task--<slug>.stopped` reads as stood-down to the
			// keep-alive, so the marker is part of the release, not a tidy-up.
			dir := ginkgo.GinkgoT().TempDir()
			gomega.Expect(os.MkdirAll(filepath.Join(dir, "25 Tasks"), 0o755)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(
				filepath.Join(dir, "25 Tasks", "Alpha.md"), []byte("---\n---\n"), 0o644),
			).To(gomega.Succeed())

			previousRefs := leafVaultRefs
			leafVaultRefs = func(context.Context) ([]pkg.VaultRef, error) {
				return []pkg.VaultRef{{Path: dir, TasksDir: "25 Tasks"}}, nil
			}
			ginkgo.DeferCleanup(func() { leafVaultRefs = previousRefs })

			previousWriter := leafFieldWriter
			leafFieldWriter = func(context.Context, string, string, string, string, bool) (string, error) {
				return "", nil
			}
			ginkgo.DeferCleanup(func() { leafFieldWriter = previousWriter })

			var cleared []string
			previousClearer := leafMarkerClearer
			leafMarkerClearer = func(_ context.Context, subject, branch string) error {
				cleared = append(cleared, subject+"/"+branch)
				return nil
			}
			ginkgo.DeferCleanup(func() { leafMarkerClearer = previousClearer })

			out, code := run(runTaskStanddown, "--clear", "--subject", "Alpha")
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out).To(gomega.ContainSubstring("cleared"))
			gomega.Expect(cleared).To(gomega.Equal([]string{"Alpha/task"}))
		})

		ginkgo.It("--clear reports a marker that cannot be removed as `cannot-tell`", func() {
			// The Python case `test_a_clear_that_cannot_remove_the_marker_is_cannot_tell`:
			// the fields are gone but the marker still stands, so the subject still reads
			// as stopped — reporting `cleared` here would be a false release.
			dir := ginkgo.GinkgoT().TempDir()
			gomega.Expect(os.MkdirAll(filepath.Join(dir, "25 Tasks"), 0o755)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(
				filepath.Join(dir, "25 Tasks", "Alpha.md"), []byte("---\n---\n"), 0o644),
			).To(gomega.Succeed())

			previousRefs := leafVaultRefs
			leafVaultRefs = func(context.Context) ([]pkg.VaultRef, error) {
				return []pkg.VaultRef{{Path: dir, TasksDir: "25 Tasks"}}, nil
			}
			ginkgo.DeferCleanup(func() { leafVaultRefs = previousRefs })

			previousWriter := leafFieldWriter
			leafFieldWriter = func(context.Context, string, string, string, string, bool) (string, error) {
				return "", nil
			}
			ginkgo.DeferCleanup(func() { leafFieldWriter = previousWriter })

			previousClearer := leafMarkerClearer
			leafMarkerClearer = func(context.Context, string, string) error {
				return stderrors.New("marker removal failed")
			}
			ginkgo.DeferCleanup(func() { leafMarkerClearer = previousClearer })

			out, code := run(runTaskStanddown, "--clear", "--subject", "Alpha")
			gomega.Expect(code).NotTo(gomega.Equal(0))
			gomega.Expect(out).To(gomega.ContainSubstring("cannot-tell"))
			gomega.Expect(out).NotTo(gomega.ContainSubstring("cleared"))
		})

		ginkgo.It("--clear removes exactly `stopped`, `stop_date` and `running`, and passes the stem", func() {
			// Two Python cases in one: `test_clear_removes_the_stop_keys_and_running`
			// (`running` goes with the pair, because a page left at `running: false`
			// retires a subject the operator just released) and
			// `test_the_writer_gets_the_stem_not_the_path` (the writer is addressed by
			// title, so passing the path would name a page that does not exist).
			dir := ginkgo.GinkgoT().TempDir()
			gomega.Expect(os.MkdirAll(filepath.Join(dir, "25 Tasks"), 0o755)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(
				filepath.Join(dir, "25 Tasks", "Alpha.md"), []byte("---\n---\n"), 0o644),
			).To(gomega.Succeed())

			previousRefs := leafVaultRefs
			leafVaultRefs = func(context.Context) ([]pkg.VaultRef, error) {
				return []pkg.VaultRef{{Path: dir, TasksDir: "25 Tasks"}}, nil
			}
			ginkgo.DeferCleanup(func() { leafVaultRefs = previousRefs })

			var keys, titles []string
			previousWriter := leafFieldWriter
			leafFieldWriter = func(
				_ context.Context, vault, title, key, value string, clear bool,
			) (string, error) {
				keys = append(keys, key)
				titles = append(titles, title)
				gomega.Expect(clear).To(gomega.BeTrue(), "the clear path clears, it does not set")
				return "", nil
			}
			ginkgo.DeferCleanup(func() { leafFieldWriter = previousWriter })

			previousClearer := leafMarkerClearer
			leafMarkerClearer = func(context.Context, string, string) error { return nil }
			ginkgo.DeferCleanup(func() { leafMarkerClearer = previousClearer })

			_, code := run(runTaskStanddown, "--clear", "--subject", "Alpha")
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(keys).To(gomega.Equal([]string{"stopped", "stop_date", "running"}))
			gomega.Expect(titles).To(gomega.Equal([]string{"Alpha", "Alpha", "Alpha"}),
				"the writer is addressed by stem, never by path")
		})

		ginkgo.It("--clear reports an unreadable vault list as `cannot-tell`, not `no-task`", func() {
			// The Python case `test_a_degraded_resolver_is_cannot_tell_not_no_task`: a failed
			// read collapses to `no-task` unless it is distinguished, and `no-task` means
			// "nothing to release" — the one verdict a caller acts on by doing nothing.
			previousRefs := leafVaultRefs
			leafVaultRefs = func(context.Context) ([]pkg.VaultRef, error) {
				return nil, stderrors.New("vault-cli config list: boom")
			}
			ginkgo.DeferCleanup(func() { leafVaultRefs = previousRefs })

			out, code := run(runTaskStanddown, "--clear", "--subject", "Alpha")
			gomega.Expect(code).NotTo(gomega.Equal(0))
			gomega.Expect(out).To(gomega.ContainSubstring("cannot-tell"))
			gomega.Expect(out).NotTo(gomega.ContainSubstring("no-task"))
		})

		ginkgo.It("--subject records the stop and clears the page's `running`", func() {
			dir := ginkgo.GinkgoT().TempDir()
			gomega.Expect(os.MkdirAll(filepath.Join(dir, "25 Tasks"), 0o755)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(
				filepath.Join(dir, "25 Tasks", "Alpha.md"), []byte("---\n---\n"), 0o644),
			).To(gomega.Succeed())

			previousRefs := leafVaultRefs
			leafVaultRefs = func(context.Context) ([]pkg.VaultRef, error) {
				return []pkg.VaultRef{{Path: dir, TasksDir: "25 Tasks"}}, nil
			}
			ginkgo.DeferCleanup(func() { leafVaultRefs = previousRefs })

			var keys []string
			previousWriter := leafFieldWriter
			leafFieldWriter = func(
				_ context.Context, vault, title, key, value string, clear bool,
			) (string, error) {
				keys = append(keys, key+"="+value)
				return "", nil
			}
			ginkgo.DeferCleanup(func() { leafFieldWriter = previousWriter })

			var marked []string
			previousMarker := leafMarkerWriter
			leafMarkerWriter = func(_ context.Context, subject, branch string) (string, error) {
				marked = append(marked, subject+"/"+branch)
				return "alpha-slug", nil
			}
			ginkgo.DeferCleanup(func() { leafMarkerWriter = previousMarker })

			out, code := run(runTaskStanddown, "--subject", "Alpha")
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(marked).To(gomega.Equal([]string{"Alpha/task"}))
			gomega.Expect(keys).To(gomega.Equal([]string{"running=false"}),
				"a stop clears `running` and writes no `stopped`/`stop_date` field")
			gomega.Expect(out).To(gomega.ContainSubstring("stopped\t"))
		})

		ginkgo.It("--subject answers `no-task` for an unknown name and keeps the stop record", func() {
			// `commands/stop.md`: when the page clear refuses, the stop record still stands
			// — it is only the task tier that could not clear the page.
			previousRefs := leafVaultRefs
			leafVaultRefs = func(context.Context) ([]pkg.VaultRef, error) {
				return []pkg.VaultRef{{Path: ginkgo.GinkgoT().TempDir(), TasksDir: "25 Tasks"}}, nil
			}
			ginkgo.DeferCleanup(func() { leafVaultRefs = previousRefs })

			var marked int
			previousMarker := leafMarkerWriter
			leafMarkerWriter = func(context.Context, string, string) (string, error) {
				marked++
				return "slug", nil
			}
			ginkgo.DeferCleanup(func() { leafMarkerWriter = previousMarker })

			out, code := run(runTaskStanddown, "--subject", "No Such Page xyzzy")
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(out).To(gomega.ContainSubstring("no-task"))
			gomega.Expect(marked).To(gomega.Equal(1), "the marker stands even when the page cannot be stamped")
		})

		ginkgo.It("--subject answers `cannot-tell` for an unreadable vault list, never `no-task`", func() {
			previousRefs := leafVaultRefs
			leafVaultRefs = func(context.Context) ([]pkg.VaultRef, error) {
				return nil, stderrors.New("vault-cli config list: boom")
			}
			ginkgo.DeferCleanup(func() { leafVaultRefs = previousRefs })

			previousMarker := leafMarkerWriter
			leafMarkerWriter = func(context.Context, string, string) (string, error) { return "slug", nil }
			ginkgo.DeferCleanup(func() { leafMarkerWriter = previousMarker })

			out, code := run(runTaskStanddown, "--subject", "Alpha")
			gomega.Expect(code).NotTo(gomega.Equal(0))
			gomega.Expect(out).To(gomega.ContainSubstring("cannot-tell"))
			gomega.Expect(out).NotTo(gomega.ContainSubstring("no-task"))
		})

		ginkgo.It("--vault that disagrees with the page's own vault is `cannot-tell`, never a write", func() {
			// `vault-cli task set` resolves the STEM against whichever vault it is given, so
			// a page resolved in vault A plus `--vault B` writes B's same-titled task — a
			// wrong-target write reached through the very flag meant to prevent one.
			root := ginkgo.GinkgoT().TempDir()
			vaultDir := filepath.Join(root, "vault-a")
			gomega.Expect(os.MkdirAll(filepath.Join(vaultDir, "25 Tasks"), 0o755)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(
				filepath.Join(vaultDir, "25 Tasks", "Alpha.md"), []byte("---\n---\n"), 0o644),
			).To(gomega.Succeed())

			previousRefs := leafVaultRefs
			leafVaultRefs = func(context.Context) ([]pkg.VaultRef, error) {
				return []pkg.VaultRef{{Path: vaultDir, TasksDir: "25 Tasks"}}, nil
			}
			ginkgo.DeferCleanup(func() { leafVaultRefs = previousRefs })

			var wrote bool
			previousWriter := leafFieldWriter
			leafFieldWriter = func(context.Context, string, string, string, string, bool) (string, error) {
				wrote = true
				return "", nil
			}
			ginkgo.DeferCleanup(func() { leafFieldWriter = previousWriter })

			previousMarker := leafMarkerWriter
			leafMarkerWriter = func(context.Context, string, string) (string, error) { return "slug", nil }
			ginkgo.DeferCleanup(func() { leafMarkerWriter = previousMarker })

			out, code := run(runTaskStanddown, "--subject", "Alpha", "--vault", "vault-b")
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(out).To(gomega.ContainSubstring("cannot-tell"))
			gomega.Expect(wrote).To(gomega.BeFalse(), "a disagreeing --vault must write nothing")
		})

		ginkgo.It("--vault supplies the vault when the path cannot be attributed", func() {
			// `test_an_explicit_vault_overrides_the_path_detection`: an unattributable path
			// is `cannot-tell` alone, and `--vault` is the way out — never a default.
			previousRefs := leafVaultRefs
			leafVaultRefs = func(context.Context) ([]pkg.VaultRef, error) {
				return []pkg.VaultRef{{Path: ginkgo.GinkgoT().TempDir(), TasksDir: "25 Tasks"}}, nil
			}
			ginkgo.DeferCleanup(func() { leafVaultRefs = previousRefs })

			previousIndex := leafTaskIndex
			leafTaskIndex = func(context.Context) map[string]fleetsessions.TaskMeta {
				return map[string]fleetsessions.TaskMeta{"s": {Path: "/Alpha.md", Title: "Alpha"}}
			}
			ginkgo.DeferCleanup(func() { leafTaskIndex = previousIndex })

			var vaults []string
			previousWriter := leafFieldWriter
			leafFieldWriter = func(
				_ context.Context, vault, title, key, value string, clear bool,
			) (string, error) {
				vaults = append(vaults, vault)
				return "", nil
			}
			ginkgo.DeferCleanup(func() { leafFieldWriter = previousWriter })

			previousMarker := leafMarkerWriter
			leafMarkerWriter = func(context.Context, string, string) (string, error) { return "slug", nil }
			ginkgo.DeferCleanup(func() { leafMarkerWriter = previousMarker })

			_, code := run(runTaskStanddown, "--session", "s")
			gomega.Expect(code).To(gomega.Equal(1), "an unattributable path with no --vault refuses")
			gomega.Expect(vaults).To(gomega.BeEmpty(), "and it writes nothing")

			_, code = run(runTaskStanddown, "--session", "s", "--vault", "given-vault")
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(vaults).To(gomega.Equal([]string{"given-vault"}))
		})

		ginkgo.It("--session answers `handed-off` when the task moved to another session", func() {
			// The Python answered `handed-off` and exited 1: the task belongs to a
			// successor, so stopping it would stop someone else's work. `no-task` (exit 0)
			// is a different answer, which is why this is asked for separately.
			previousIndex := leafTaskIndex
			leafTaskIndex = func(context.Context) map[string]fleetsessions.TaskMeta { return nil }
			ginkgo.DeferCleanup(func() { leafTaskIndex = previousIndex })

			previousHandedOff := leafHandedOff
			leafHandedOff = func(context.Context, string) (bool, error) { return true, nil }
			ginkgo.DeferCleanup(func() { leafHandedOff = previousHandedOff })

			out, code := run(runTaskStanddown, "--session", "s")
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(out).To(gomega.ContainSubstring("handed-off"))
			gomega.Expect(out).NotTo(gomega.ContainSubstring("no-task"))
		})

		ginkgo.It("--clear names both candidates instead of picking one", func() {
			// Two pages with the same stem is the state the Python called `ambiguous`, and
			// releasing the wrong one would clear a stand-down the operator did not mean.
			dir := ginkgo.GinkgoT().TempDir()
			for _, v := range []string{"a", "b"} {
				gomega.Expect(os.MkdirAll(filepath.Join(dir, v, "25 Tasks"), 0o755)).To(gomega.Succeed())
				gomega.Expect(os.WriteFile(
					filepath.Join(dir, v, "25 Tasks", "Twin.md"), []byte("---\n---\n"), 0o644),
				).To(gomega.Succeed())
			}
			previous := leafVaultRefs
			leafVaultRefs = func(context.Context) ([]pkg.VaultRef, error) {
				return []pkg.VaultRef{
					{Path: filepath.Join(dir, "a"), TasksDir: "25 Tasks"},
					{Path: filepath.Join(dir, "b"), TasksDir: "25 Tasks"},
				}, nil
			}
			ginkgo.DeferCleanup(func() { leafVaultRefs = previous })

			out, code := run(runTaskStanddown, "--clear", "--subject", "Twin")
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(out).To(gomega.Equal("ambiguous\t\n"))
		})

		ginkgo.It("--clear reports a failed field write as `cannot-tell`, never as `cleared`", func() {
			// The Python case `test_a_failed_stop_write_is_reported_not_swallowed`, and the
			// reason `leafFieldWriter` exists: a spec that ran the real `vault-cli` would
			// mutate a real vault page. The verdict is the contract — a clear that cannot
			// run must never read as a release.
			dir := ginkgo.GinkgoT().TempDir()
			gomega.Expect(os.MkdirAll(filepath.Join(dir, "25 Tasks"), 0o755)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(
				filepath.Join(dir, "25 Tasks", "Alpha.md"), []byte("---\n---\n"), 0o644),
			).To(gomega.Succeed())

			previousRefs := leafVaultRefs
			leafVaultRefs = func(context.Context) ([]pkg.VaultRef, error) {
				return []pkg.VaultRef{{Path: dir, TasksDir: "25 Tasks"}}, nil
			}
			ginkgo.DeferCleanup(func() { leafVaultRefs = previousRefs })

			var written []string
			previousWriter := leafFieldWriter
			leafFieldWriter = func(
				_ context.Context, vault, title, key, value string, clear bool,
			) (string, error) {
				written = append(written, key)
				return "vault-cli: boom", stderrors.New("write failed")
			}
			ginkgo.DeferCleanup(func() { leafFieldWriter = previousWriter })

			out, code := run(runTaskStanddown, "--clear", "--subject", "Alpha")
			gomega.Expect(code).NotTo(gomega.Equal(0), "a refusal must not exit 0")
			gomega.Expect(out).To(gomega.ContainSubstring("cannot-tell"))
			gomega.Expect(out).NotTo(gomega.ContainSubstring("cleared"))
			gomega.Expect(written).To(gomega.Equal([]string{"stopped"}),
				"the first failing key stops the run; the other two are not attempted")
		})
	})
})

// The `defer-date --batch` mode is what `commands/open.md`'s selector calls — one
// process per vault instead of one per row. The deleted `TestOpenFlaggedSelector` cases
// asserted the inline Python selector's behaviour; these are the same four claims
// against the verb that replaced it.
var _ = ginkgo.Describe("defer-date --batch", func() {
	batch := func(input string) (string, string, int) {
		var out, errOut bytes.Buffer
		code := runDeferDateBatch(strings.NewReader(input), &out, &errOut)
		return out.String(), errOut.String(), code
	}

	ginkgo.It("answers one JSON object per line, in order, preserving each row's clock", func() {
		// The selector's `tomorrow` withholding: a future defer and a due one in the SAME
		// stream must answer differently, which a canned response cannot do.
		out, _, code := batch(
			`{"value":"2999-01-01","now":"2026-11-02T10:00:00+01:00"}` + "\n" +
				`{"value":"2026-11-02","now":"2026-11-02T10:00:00+01:00"}` + "\n")
		gomega.Expect(code).To(gomega.Equal(0))
		lines := strings.Split(strings.TrimSpace(out), "\n")
		gomega.Expect(lines).To(gomega.HaveLen(2))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring(`"state":"deferred"`))
		gomega.Expect(lines[1]).To(gomega.ContainSubstring(`"state":"due"`))
	})

	ginkgo.It("`parse` returns the full instant, never a sliced date", func() {
		// `test_block_calls_the_parser_and_never_slices`: the selector must receive the
		// instant the parser produced, offset and time intact.
		out, _, code := batch(`{"value":"2026-11-24T18:05:33+01:00","parse":true}` + "\n")
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.ContainSubstring(`"ok":true`))
		gomega.Expect(out).To(gomega.ContainSubstring(`"instant":"2026-11-24T18:05:33+01:00"`))
	})

	ginkgo.It("`parse` reports an unparseable value as ok:false with its reason", func() {
		// `test_an_unloadable_parser_fails_the_vault_loudly` — a garbage value must be
		// distinguishable from a parsed one, not silently empty.
		out, _, code := batch(`{"value":"not-a-date","parse":true}` + "\n")
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.ContainSubstring(`"ok":false`))
		gomega.Expect(out).To(gomega.ContainSubstring(`"error"`))
	})

	ginkgo.It("`as_now` with an empty value yields the current instant", func() {
		// `test_the_parser_path_falls_back_when_plugin_root_is_unset`: the caller parsing
		// its own `--now` passes no value and expects "now", not an error.
		out, _, code := batch(`{"as_now":true}` + "\n")
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.ContainSubstring(`"instant"`))
		gomega.Expect(out).NotTo(gomega.ContainSubstring(`"ok":false`))
	})

	ginkgo.It("refuses a malformed request line rather than skipping it", func() {
		out, errOut, code := batch("not json\n")
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(out).To(gomega.BeEmpty())
		gomega.Expect(errOut).To(gomega.ContainSubstring("defer-date"))
	})
})
