// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package transportreadwalk_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/transportreadwalk"
)

func TestTransportReadWalk(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "transport-read-walk suite")
}

// fixtureCase is one captured Python run: argv, stdout, stderr and exit code.
type fixtureCase struct {
	Name   string   `json:"name"`
	Args   []string `json:"args"`
	Stdout string   `json:"stdout"`
	Stderr string   `json:"stderr"`
	Exit   int      `json:"exit"`
}

// readFixtures loads the three captured cases.
func readFixtures() []fixtureCase {
	raw, err := os.ReadFile("../../testdata/transportreadwalk/fixtures.json")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []fixtureCase
	gomega.Expect(json.Unmarshal(raw, &cases)).To(gomega.Succeed())
	return cases
}

// stageCorpus copies the synthetic corpus (which carries the walk script copy)
// into a fresh temp directory and returns it.
func stageCorpus() string {
	dir := ginkgo.GinkgoT().TempDir()
	entries, err := os.ReadDir("../../testdata/transportreadwalk/corpus")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join("../../testdata/transportreadwalk/corpus", entry.Name()))
		gomega.Expect(readErr).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(filepath.Join(dir, entry.Name()), raw, 0o600)).To(gomega.Succeed())
	}
	return dir
}

// sortedEdges returns the edges in canonical order for order-insensitive comparison.
func sortedEdges(edges []transportreadwalk.Edge) []transportreadwalk.Edge {
	out := append([]transportreadwalk.Edge{}, edges...)
	sort.Slice(out, func(i, j int) bool {
		left, right := out[i], out[j]
		if left.FromFile != right.FromFile {
			return left.FromFile < right.FromFile
		}
		if left.FromFunction != right.FromFunction {
			return left.FromFunction < right.FromFunction
		}
		if left.ToFile != right.ToFile {
			return left.ToFile < right.ToFile
		}
		return left.ToFunction < right.ToFunction
	})
	return out
}

// sortedReached returns the reached entries in canonical order for
// order-insensitive comparison.
func sortedReached(reached []transportreadwalk.Reached) []transportreadwalk.Reached {
	out := append([]transportreadwalk.Reached{}, reached...)
	key := func(item transportreadwalk.Reached) string {
		via := ""
		if item.ReachedVia != nil {
			via = *item.ReachedVia
		}
		return string(rune(item.Depth)) + "|" + item.File + "|" + item.Function + "|" + via
	}
	sort.Slice(out, func(i, j int) bool { return key(out[i]) < key(out[j]) })
	return out
}

var _ = ginkgo.Describe("parity with the captured Python fixture", func() {
	for _, fixture := range readFixtures() {
		ginkgo.It(fixture.Name, func() {
			dir := stageCorpus()
			ginkgo.GinkgoT().Setenv("TRANSPORT_READ_WALK_SCRIPTS_DIR", dir)
			// Empty PATH: the Go home must not need an interpreter or any subprocess.
			ginkgo.GinkgoT().Setenv("PATH", "")
			var stdout, stderr bytes.Buffer
			exit := transportreadwalk.Run(context.Background(), fixture.Args, &stdout, &stderr)
			gomega.Expect(exit).To(gomega.Equal(fixture.Exit), "exit code")
			gomega.Expect(stderr.String()).To(gomega.Equal(fixture.Stderr), "stderr")
			if fixture.Name != "json" {
				gomega.Expect(stdout.String()).To(gomega.Equal(fixture.Stdout), "stdout")
				return
			}
			var got, want transportreadwalk.Report
			gomega.Expect(json.Unmarshal(stdout.Bytes(), &got)).To(gomega.Succeed())
			gomega.Expect(json.Unmarshal([]byte(fixture.Stdout), &want)).To(gomega.Succeed())
			gomega.Expect(got.Seeds).To(gomega.Equal(want.Seeds), "seeds")
			gomega.Expect(sortedEdges(got.Edges)).To(gomega.Equal(sortedEdges(want.Edges)), "edges sorted")
			gomega.Expect(sortedReached(got.Reached)).To(gomega.Equal(sortedReached(want.Reached)), "reached sorted")
		})
	}
})

var _ = ginkgo.Describe("argument handling", func() {
	run := func(argv ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		exit := transportreadwalk.Run(context.Background(), argv, &stdout, &stderr)
		return exit, stdout.String(), stderr.String()
	}

	ginkgo.It("prints argparse's help and exits 0", func() {
		exit, stdout, stderr := run("--help")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stderr).To(gomega.BeEmpty())
		gomega.Expect(stdout).To(gomega.ContainSubstring("usage: transport-read-walk.py [-h] [--json]"))
		gomega.Expect(stdout).To(gomega.ContainSubstring("--json      emit JSON"))
	})

	ginkgo.It("refuses an unknown flag with argparse's usage error and exit 2", func() {
		exit, stdout, stderr := run("--no-such-flag")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stdout).To(gomega.BeEmpty())
		gomega.Expect(stderr).To(gomega.Equal(
			"usage: transport-read-walk.py [-h] [--json]\n" +
				"transport-read-walk.py: error: unrecognized arguments: --no-such-flag\n"))
	})

	ginkgo.It("accepts an unambiguous long-option prefix as argparse does", func() {
		ginkgo.GinkgoT().Setenv("TRANSPORT_READ_WALK_SCRIPTS_DIR", stageCorpus())
		exit, stdout, stderr := run("--j")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stderr).To(gomega.BeEmpty())
		gomega.Expect(stdout).To(gomega.HavePrefix("{\n  \"seeds\": ["))
	})
})

var _ = ginkgo.Describe("walk semantics", func() {
	// walk runs the package over one synthetic scripts directory and returns the report.
	walk := func(files map[string]string) transportreadwalk.Report {
		dir := ginkgo.GinkgoT().TempDir()
		for name, content := range files {
			path := filepath.Join(dir, name)
			gomega.Expect(os.WriteFile(path, []byte(content), 0o600)).To(gomega.Succeed())
		}
		report, err := transportreadwalk.Build(context.Background(), dir)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		return report
	}

	ginkgo.It("finds a seed, its caller edge and the closure", func() {
		report := walk(map[string]string{
			"a.py": "import subprocess\n" +
				"def raw():\n" +
				"    return subprocess.run([\"wezterm\", \"cli\", \"list\"])\n" +
				"def wrapped():\n" +
				"    return raw()\n",
			"b.py": "import a_mod\n" +
				"def top():\n" +
				"    return a_mod.wrapped()\n",
		})
		gomega.Expect(report.Seeds).To(gomega.Equal([]transportreadwalk.Seed{
			{File: "a.py", Function: "raw", Tools: []string{"wezterm"}},
		}))
		gomega.Expect(sortedEdges(report.Edges)).To(gomega.Equal([]transportreadwalk.Edge{
			{FromFile: "a.py", FromFunction: "wrapped", ToFile: "a.py", ToFunction: "raw"},
		}))
	})

	ginkgo.It("finds calls inside f-strings and resolves alias loads", func() {
		report := walk(map[string]string{
			"a.py": "import subprocess\n" +
				"def helper():\n" +
				"    return 1\n" +
				"def seed():\n" +
				"    subprocess.run([\"ps\"])\n" +
				"    return f\"{helper()}\"\n",
			"b.py": "def _load(name, filename):\n" +
				"    return filename\n" +
				"a = _load(\"a\", \"a.py\")\n" +
				"def caller():\n" +
				"    return a.seed()\n",
		})
		gomega.Expect(sortedEdges(report.Edges)).To(gomega.Equal([]transportreadwalk.Edge{
			{FromFile: "a.py", FromFunction: "seed", ToFile: "a.py", ToFunction: "helper"},
			{FromFile: "b.py", FromFunction: "caller", ToFile: "a.py", ToFunction: "seed"},
		}))
	})

	ginkgo.It("keeps the last definition of a duplicated function name", func() {
		report := walk(map[string]string{
			"a.py": "def dup():\n" +
				"    return 1\n" +
				"def dup():\n" +
				"    return 2\n" +
				"def caller():\n" +
				"    return dup()\n",
		})
		gomega.Expect(sortedEdges(report.Edges)).To(gomega.Equal([]transportreadwalk.Edge{
			{FromFile: "a.py", FromFunction: "caller", ToFile: "a.py", ToFunction: "dup"},
		}))
	})

	ginkgo.It("parses modern syntax: match, walrus, decorators, comprehensions", func() {
		report := walk(map[string]string{
			"a.py": "import functools\n" +
				"@functools.lru_cache(maxsize=None)\n" +
				"def cached(n):\n" +
				"    return n\n" +
				"def walk(values):\n" +
				"    return [cached(v) for v in values if (x := cached(v))]\n" +
				"def classify(value):\n" +
				"    match value:\n" +
				"        case 1:\n" +
				"            return cached(1)\n" +
				"        case _:\n" +
				"            return None\n",
		})
		gomega.Expect(sortedEdges(report.Edges)).To(gomega.Equal([]transportreadwalk.Edge{
			{FromFile: "a.py", FromFunction: "classify", ToFile: "a.py", ToFunction: "cached"},
			{FromFile: "a.py", FromFunction: "walk", ToFile: "a.py", ToFunction: "cached"},
		}))
	})

	ginkgo.It("includes a call in a nested function under both functions", func() {
		report := walk(map[string]string{
			"a.py": "def inner():\n" +
				"    return 1\n" +
				"def outer():\n" +
				"    def nested():\n" +
				"        return inner()\n" +
				"    return nested()\n",
		})
		gomega.Expect(sortedEdges(report.Edges)).To(gomega.Equal([]transportreadwalk.Edge{
			{FromFile: "a.py", FromFunction: "nested", ToFile: "a.py", ToFunction: "inner"},
			{FromFile: "a.py", FromFunction: "outer", ToFile: "a.py", ToFunction: "inner"},
			{FromFile: "a.py", FromFunction: "outer", ToFile: "a.py", ToFunction: "nested"},
		}))
	})

	ginkgo.It("does not count stdlib calls or undefined names as edges", func() {
		report := walk(map[string]string{
			"a.py": "import os\n" +
				"def seed():\n" +
				"    os.path.join(\"a\", \"b\")\n" +
				"    return nowhere()\n",
		})
		gomega.Expect(report.Edges).To(gomega.BeEmpty())
	})

	ginkgo.It("parses a conversion and a format spec in one f-string field", func() {
		report := walk(map[string]string{
			"a.py": "def helper():\n" +
				"    return 1\n" +
				"def caller():\n" +
				"    return f\"{helper()!r:>10}\"\n",
		})
		gomega.Expect(sortedEdges(report.Edges)).To(gomega.Equal([]transportreadwalk.Edge{
			{FromFile: "a.py", FromFunction: "caller", ToFile: "a.py", ToFunction: "helper"},
		}))
	})

	ginkgo.It("parses async def and its body", func() {
		report := walk(map[string]string{
			"a.py": "def helper():\n" +
				"    return 1\n" +
				"async def caller():\n" +
				"    return helper()\n",
		})
		gomega.Expect(sortedEdges(report.Edges)).To(gomega.Equal([]transportreadwalk.Edge{
			{FromFile: "a.py", FromFunction: "caller", ToFile: "a.py", ToFunction: "helper"},
		}))
	})

	ginkgo.It("parses a file ending inside an indented block with no trailing newline", func() {
		report := walk(map[string]string{
			"a.py": "def helper():\n    return 1\ndef caller():\n    return helper()",
		})
		gomega.Expect(sortedEdges(report.Edges)).To(gomega.Equal([]transportreadwalk.Edge{
			{FromFile: "a.py", FromFunction: "caller", ToFile: "a.py", ToFunction: "helper"},
		}))
	})

	ginkgo.It("parses parenthesized yield expressions", func() {
		report := walk(map[string]string{
			"a.py": "def helper():\n" +
				"    return 1\n" +
				"def gen():\n" +
				"    x = (yield helper())\n" +
				"    return (yield)\n",
		})
		gomega.Expect(sortedEdges(report.Edges)).To(gomega.Equal([]transportreadwalk.Edge{
			{FromFile: "a.py", FromFunction: "gen", ToFile: "a.py", ToFunction: "helper"},
		}))
	})

	ginkgo.It("parses f-strings with a format-spec # and the debug = suffix", func() {
		report := walk(map[string]string{
			"a.py": "def helper():\n" +
				"    return 1\n" +
				"def caller():\n" +
				"    return f\"{helper():#x} {helper()=} {255:#x}\"\n",
		})
		gomega.Expect(sortedEdges(report.Edges)).To(gomega.Equal([]transportreadwalk.Edge{
			{FromFile: "a.py", FromFunction: "caller", ToFile: "a.py", ToFunction: "helper"},
		}))
	})

	ginkgo.It("parses a parenthesized with statement", func() {
		report := walk(map[string]string{
			"a.py": "def helper():\n" +
				"    return 1\n" +
				"def caller():\n" +
				"    with (open(\"a\") as fh, open(\"b\") as gh):\n" +
				"        return helper()\n",
		})
		gomega.Expect(sortedEdges(report.Edges)).To(gomega.Equal([]transportreadwalk.Edge{
			{FromFile: "a.py", FromFunction: "caller", ToFile: "a.py", ToFunction: "helper"},
		}))
	})

	ginkgo.It("parses except*, PEP 695 type parameters and type aliases", func() {
		report := walk(map[string]string{
			"a.py": "def helper():\n" +
				"    return 1\n" +
				"type Alias = list[int]\n" +
				"type GenericAlias[T] = list[T]\n" +
				"def generic[T](value: T) -> T:\n" +
				"    return helper()\n" +
				"class Box[T]:\n" +
				"    def method(self):\n" +
				"        try:\n" +
				"            return helper()\n" +
				"        except* ValueError:\n" +
				"            return None\n" +
				"        finally:\n" +
				"            del a,\n",
		})
		gomega.Expect(sortedEdges(report.Edges)).To(gomega.Equal([]transportreadwalk.Edge{
			{FromFile: "a.py", FromFunction: "generic", ToFile: "a.py", ToFunction: "helper"},
			{FromFile: "a.py", FromFunction: "method", ToFile: "a.py", ToFunction: "helper"},
		}))
	})

	ginkgo.It("stops a number literal before a following keyword and handles CRLF", func() {
		report := walk(map[string]string{
			"a.py": "def helper():\n" +
				"    return 1\n" +
				"def caller():\n" +
				"    x = 1if True else 2\r\n" +
				"    y = \"line \\\r\ncontinued\"\r\n" +
				"    return f\"{f'{helper()}'}\"\r\n",
		})
		gomega.Expect(sortedEdges(report.Edges)).To(gomega.Equal([]transportreadwalk.Edge{
			{FromFile: "a.py", FromFunction: "caller", ToFile: "a.py", ToFunction: "helper"},
		}))
	})

	ginkgo.It("treats quotes inside an f-string format spec as literal text", func() {
		report := walk(map[string]string{
			"a.py": "def helper():\n" +
				"    return 1\n" +
				"def caller():\n" +
				"    return f\"{helper():'>10}\"\n",
		})
		gomega.Expect(sortedEdges(report.Edges)).To(gomega.Equal([]transportreadwalk.Edge{
			{FromFile: "a.py", FromFunction: "caller", ToFile: "a.py", ToFunction: "helper"},
		}))
	})

	ginkgo.It("ignores a non-regular .py entry such as a named pipe", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(filepath.Join(dir, "a.py"), []byte("def f():\n    return 1\n"), 0o600)).
			To(gomega.Succeed())
		fifo := filepath.Join(dir, "pipe.py")
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			ginkgo.Skip("mkfifo unsupported: " + err.Error())
		}
		report, err := transportreadwalk.Build(context.Background(), dir)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(report.Edges).To(gomega.BeEmpty())
	})
})
