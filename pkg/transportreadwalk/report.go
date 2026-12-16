// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package transportreadwalk ports `scripts/transport-read-walk.py`: a call-graph
// walk from every transport call site (`subprocess.run(["wezterm", ...])` or
// `["ps", ...]`) to its in-repo callers, to closure.
//
// Ported from the Python script this command replaces. The Python parsed
// `scripts/*.py` with `ast.parse`; this package carries a minimal Python
// tokenizer and structural parser that produces the subset of the AST the walk
// reads — function definitions, assignments, calls and string constants. The
// three captured cases in `testdata/transportreadwalk/` are the parity contract:
// text output is byte-identical, and the `--json` `edges` and `reached` arrays
// compare sorted because Python's set iteration order is an artifact.
package transportreadwalk

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bborbe/errors"
)

// Seed is one transport call site: a function whose own subprocess call names a
// transport tool.
type Seed struct {
	File     string   `json:"file"`
	Function string   `json:"function"`
	Tools    []string `json:"tools"`
}

// Edge is one caller edge: a function calling an in-repo function.
type Edge struct {
	FromFile     string `json:"from_file"`
	FromFunction string `json:"from_function"`
	ToFile       string `json:"to_file"`
	ToFunction   string `json:"to_function"`
}

// Reached is one function in the closure from the seeds.
type Reached struct {
	File       string   `json:"file"`
	Function   string   `json:"function"`
	Depth      int      `json:"depth"`
	ReachedVia *string  `json:"reached_via"`
	Tools      []string `json:"tools"`
}

// Report is the walk's full result — the shape the Python's `--json` prints.
type Report struct {
	Seeds   []Seed    `json:"seeds"`
	Edges   []Edge    `json:"edges"`
	Reached []Reached `json:"reached"`
}

// fileInfo is one parsed script: its functions, their discovery order and its
// module aliases.
type fileInfo struct {
	basename  string
	functions map[string]*Node
	order     []string
	aliases   map[string]string
}

// callee is one in-repo function a node calls. An empty target means same file.
type callee struct {
	target string
	name   string
}

// sourceFiles lists the `.py` files in dir, sorted by full path — the Python's
// `source_files()`.
func sourceFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	paths := []string{}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".py") {
			continue
		}
		path := filepath.Join(dir, name)
		info, statErr := os.Stat(path)
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths, nil
}

// fileFunctions collects every function definition in the module, by name, in
// Python `ast.walk` discovery order; a later definition of the same name wins
// the value but keeps the first position.
func fileFunctions(tree *Node) (map[string]*Node, []string) {
	functions := map[string]*Node{}
	var order []string
	walkBreadthFirst(tree, func(node *Node) {
		if node.Kind != kindFunctionDef {
			return
		}
		if _, seen := functions[node.Name]; !seen {
			order = append(order, node.Name)
		}
		functions[node.Name] = node
	})
	return functions, order
}

// moduleAliases maps a local name to a sibling `.py` basename from importlib
// load assignments, walking every assignment in the module.
func moduleAliases(tree *Node) map[string]string {
	aliases := map[string]string{}
	walkBreadthFirst(tree, func(node *Node) {
		if node.Kind != kindAssign {
			return
		}
		for _, target := range node.Targets {
			if target.Kind != kindName {
				continue
			}
			collectAliases(node.Value, target.Name, aliases)
		}
	})
	return aliases
}

// collectAliases records every call argument string ending `.py` under name.
func collectAliases(value *Node, name string, aliases map[string]string) {
	walkBreadthFirst(value, func(sub *Node) {
		if sub.Kind != kindCall {
			return
		}
		for _, arg := range sub.Args {
			if arg.Kind == kindConstant && arg.IsStr && strings.HasSuffix(arg.StrVal, ".py") {
				aliases[name] = arg.StrVal
			}
		}
	})
}

// subprocessTools returns the sorted transport tools a function's own
// `subprocess.<x>([...])` calls name.
func subprocessTools(node *Node) []string {
	found := map[string]bool{}
	walkBreadthFirst(node, func(sub *Node) {
		if sub.Kind != kindCall {
			return
		}
		fn := sub.Func
		if fn.Kind != kindAttribute || len(fn.Children) != 1 {
			return
		}
		value := fn.Children[0]
		if value.Kind != kindName || value.Name != "subprocess" {
			return
		}
		for _, arg := range sub.Args {
			if arg.Kind != kindList || len(arg.Elts) == 0 {
				continue
			}
			head := arg.Elts[0]
			if head.Kind == kindConstant && head.IsStr &&
				(head.StrVal == "wezterm" || head.StrVal == "ps") {
				found[head.StrVal] = true
			}
		}
	})
	tools := make([]string, 0, len(found))
	for tool := range found {
		tools = append(tools, tool)
	}
	sort.Strings(tools)
	return tools
}

// callees returns the in-repo functions a node calls: bare names are
// same-module, `alias.attr()` resolves through the alias map, anything else is
// not in-repo.
func callees(node *Node, aliases map[string]string) []callee {
	seen := map[callee]bool{}
	var out []callee
	walkBreadthFirst(node, func(sub *Node) {
		if sub.Kind != kindCall {
			return
		}
		fn := sub.Func
		var item callee
		switch {
		case fn.Kind == kindName:
			item = callee{name: fn.Name}
		case fn.Kind == kindAttribute && len(fn.Children) == 1 &&
			fn.Children[0].Kind == kindName:
			target := aliases[fn.Children[0].Name]
			if target == "" {
				return
			}
			item = callee{target: target, name: fn.Name}
		default:
			return
		}
		if seen[item] {
			return
		}
		seen[item] = true
		out = append(out, item)
	})
	return out
}

// build parses every script in dir and returns the seeds and caller edges.
func build(ctx context.Context, dir string) (Report, error) {
	paths, err := sourceFiles(dir)
	if err != nil {
		return Report{}, err
	}
	perFile := make([]*fileInfo, 0, len(paths))
	index := map[string]*fileInfo{}
	for _, path := range paths {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Report{}, ctxErr
		}
		info, parseErr := parseFile(path)
		if parseErr != nil {
			return Report{}, errors.Wrapf(ctx, parseErr, "%s", filepath.Base(path))
		}
		perFile = append(perFile, info)
		index[info.basename] = info
	}
	seeds := []Seed{}
	edges := []Edge{}
	for _, info := range perFile {
		for _, fname := range info.order {
			node := info.functions[fname]
			if tools := subprocessTools(node); len(tools) > 0 {
				seeds = append(seeds, Seed{File: info.basename, Function: fname, Tools: tools})
			}
			edges = appendEdges(edges, info, fname, index)
		}
	}
	return Report{Seeds: seeds, Edges: edges}, nil
}

// parseFile reads and parses one script into its fileInfo.
func parseFile(path string) (*fileInfo, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	tree, err := parseSource(string(src))
	if err != nil {
		return nil, err
	}
	functions, order := fileFunctions(tree)
	return &fileInfo{
		basename:  filepath.Base(path),
		functions: functions,
		order:     order,
		aliases:   moduleAliases(tree),
	}, nil
}

// appendEdges adds the edges for one function, keeping only callees that exist
// in a file this walk parsed.
func appendEdges(edges []Edge, info *fileInfo, fname string, index map[string]*fileInfo) []Edge {
	for _, item := range callees(info.functions[fname], info.aliases) {
		calleeFile := item.target
		if calleeFile == "" {
			calleeFile = info.basename
		}
		target, ok := index[calleeFile]
		if !ok {
			continue
		}
		if _, exists := target.functions[item.name]; !exists {
			continue
		}
		edges = append(edges, Edge{
			FromFile:     info.basename,
			FromFunction: fname,
			ToFile:       calleeFile,
			ToFunction:   item.name,
		})
	}
	return edges
}

// walkToClosure follows caller edges backwards from every seed, breadth-first,
// to closure.
func walkToClosure(seeds []Seed, edges []Edge) []Reached {
	type key struct{ file, function string }
	byCallee := map[key][]Edge{}
	for _, edge := range edges {
		k := key{edge.ToFile, edge.ToFunction}
		byCallee[k] = append(byCallee[k], edge)
	}
	seedTools := map[key][]string{}
	for _, seed := range seeds {
		seedTools[key{seed.File, seed.Function}] = seed.Tools
	}
	seen := map[key]bool{}
	type entry struct {
		key    key
		depth  int
		via    string
		hasVia bool
	}
	queue := []entry{}
	for _, seed := range seeds {
		k := key{seed.File, seed.Function}
		seen[k] = true
		queue = append(queue, entry{key: k})
	}
	reached := []Reached{}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		reached = append(reached, reachedEntry(current.key.file, current.key.function,
			current.depth, current.via, current.hasVia, seedTools[current.key]))
		for _, edge := range byCallee[current.key] {
			next := key{edge.FromFile, edge.FromFunction}
			if seen[next] {
				continue
			}
			seen[next] = true
			queue = append(queue, entry{
				key:    next,
				depth:  current.depth + 1,
				via:    current.key.file + ":" + current.key.function,
				hasVia: true,
			})
		}
	}
	return reached
}

// reachedEntry builds one reached record.
func reachedEntry(file, function string, depth int, via string, hasVia bool, tools []string) Reached {
	if tools == nil {
		tools = []string{}
	}
	var viaPtr *string
	if hasVia {
		v := via
		viaPtr = &v
	}
	return Reached{
		File:       file,
		Function:   function,
		Depth:      depth,
		ReachedVia: viaPtr,
		Tools:      tools,
	}
}

// Build walks dir and returns the full report.
func Build(ctx context.Context, dir string) (Report, error) {
	report, err := build(ctx, dir)
	if err != nil {
		return Report{}, err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return Report{}, ctxErr
	}
	report.Reached = walkToClosure(report.Seeds, report.Edges)
	return report, nil
}

// sortedSeeds returns the seeds in text-output order.
func sortedSeeds(seeds []Seed) []Seed {
	out := append([]Seed{}, seeds...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		return out[i].Function < out[j].Function
	})
	return out
}

// sortedEdges returns the edges in text-output order.
func sortedEdges(edges []Edge) []Edge {
	out := append([]Edge{}, edges...)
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

// sortedReached returns the reached functions in text-output order.
func sortedReached(reached []Reached) []Reached {
	out := append([]Reached{}, reached...)
	sort.Slice(out, func(i, j int) bool {
		left, right := out[i], out[j]
		if left.Depth != right.Depth {
			return left.Depth < right.Depth
		}
		if left.File != right.File {
			return left.File < right.File
		}
		return left.Function < right.Function
	})
	return out
}

// writeText prints the human-readable edge list.
func writeText(out io.Writer, report Report) error {
	var b strings.Builder
	fmt.Fprintf(&b, "== transport call sites (seeds): %d\n", len(report.Seeds))
	for _, seed := range sortedSeeds(report.Seeds) {
		fmt.Fprintf(&b, "  %s:%s  [%s]\n", seed.File, seed.Function, strings.Join(seed.Tools, ", "))
	}
	fmt.Fprintln(&b)
	fmt.Fprintf(&b, "== caller edges: %d\n", len(report.Edges))
	for _, edge := range sortedEdges(report.Edges) {
		fmt.Fprintf(&b, "  %s:%s -> %s:%s\n",
			edge.FromFile, edge.FromFunction, edge.ToFile, edge.ToFunction)
	}
	fmt.Fprintln(&b)
	fmt.Fprintf(&b, "== closure from the seeds: %d functions\n", len(report.Reached))
	for _, item := range sortedReached(report.Reached) {
		via := ""
		if item.ReachedVia != nil {
			via = "  (via " + *item.ReachedVia + ")"
		}
		tools := ""
		if len(item.Tools) > 0 {
			tools = " [" + strings.Join(item.Tools, ", ") + "]"
		}
		fmt.Fprintf(&b, "  d%d  %s:%s%s%s\n", item.Depth, item.File, item.Function, tools, via)
	}
	_, err := io.WriteString(out, b.String())
	return err
}

// writeJSON prints the machine-readable report in Python's json.dumps(indent=2)
// layout: two-space indent, `": "` separators, no HTML escaping, trailing newline.
func writeJSON(out io.Writer, report Report) error {
	encoder := json.NewEncoder(out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	return encoder.Encode(report)
}
