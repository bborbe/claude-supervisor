// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package mcpversiongap

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
)

// MainDeps are the entry point's seams.
type MainDeps struct {
	Stdout io.Writer
	Stderr io.Writer
	Probe  func(ProbeArgs, ProbeDeps) Reading
	Deps   ProbeDeps
	// ReadDump reads a recorded dump file.
	ReadDump func(path string) (string, error)
}

// Main runs the reading and prints it in the requested form.
//
// ⚠️ **A missing or unreadable dump is `unread` (exit 2), never a traceback.** An escaping error
// prints a traceback and exits 1 — the DIVERGENT code — so a typo'd path would read as a version
// divergence to any caller checking `$?`. That is the tool lying in the most damaging direction.
func Main(argv []string, deps MainDeps) int {
	fs := flag.NewFlagSet("mcp-version-gap", flag.ContinueOnError)
	fs.SetOutput(deps.Stderr)
	port := fs.Int("port", 9000, "the port the server listens on")
	repo := fs.String("repo", "", "the release repo (default: the binary's own module)")
	pid := fs.Int("pid", 0, "skip lsof and use this pid")
	binary := fs.String("binary", "", "skip ps and use this binary path")
	buildInfoPath := fs.String("build-info", "", "read a recorded `go version -m` dump")
	releasesPath := fs.String("releases-json", "", "read a recorded `gh release list` dump")
	runningVersion := fs.String("running-version", "", "FED: compare this as the running side")
	releasedTag := fs.String("released-tag", "", "FED: compare against this tag")
	line := fs.Bool("line", false, "print ONE line for a round's render")
	jsonOut := fs.Bool("json", false, "print the reading as JSON")
	if err := fs.Parse(argv); err != nil {
		return 2
	}

	args := ProbeArgs{
		Port: *port, Repo: *repo, PID: *pid, Binary: *binary,
		RunningOverride: *runningVersion, ReleasedOverride: *releasedTag,
	}
	probeDeps := deps.Deps

	if *buildInfoPath != "" {
		dump, err := deps.ReadDump(*buildInfoPath)
		if err != nil {
			return emit(deps, unread(Reading{Port: args.Port},
				"could not read a dump file: "+err.Error()), *line, *jsonOut)
		}
		base := probeDeps.ReadBuildInfo
		probeDeps.ReadBuildInfo = func(string) (BuildInfo, string) {
			return ReadBuildInfo("", dump, nil)
		}
		_ = base
	}
	if *releasesPath != "" {
		dump, err := deps.ReadDump(*releasesPath)
		if err != nil {
			return emit(deps, unread(Reading{Port: args.Port},
				"could not read a dump file: "+err.Error()), *line, *jsonOut)
		}
		probeDeps.ReadReleases = func(string) ([]string, string) {
			return ReadReleases("", dump, nil)
		}
	}

	probe := deps.Probe
	if probe == nil {
		probe = Probe
	}
	return emit(deps, probe(args, probeDeps), *line, *jsonOut)
}

// emit prints the reading and returns its exit code.
func emit(deps MainDeps, reading Reading, line, jsonOut bool) int {
	switch {
	case jsonOut:
		encoded, _ := json.MarshalIndent(reading, "", "  ")
		_, _ = deps.Stdout.Write(append(encoded, '\n'))
	case line:
		_, _ = fmt.Fprintln(deps.Stdout, RenderLine(reading))
	default:
		_, _ = fmt.Fprintln(deps.Stdout, Render(reading))
	}
	return ExitCode(reading.State)
}
