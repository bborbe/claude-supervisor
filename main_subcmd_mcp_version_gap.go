// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/mcpversiongap"
)

// `claude-wrapper mcp-version-gap` — does the MCP server's binary match a release, ported from
// the Python member it replaced.
//
// ⚠️ The `.py` stays until the SC2/SC3 evidence is quoted.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("mcp-version-gap", func(argv []string) int {
		return mcpversiongap.Main(argv, mcpVersionGapDeps())
	})
}

// mcpVersionGapDeps wires the four reads to the live system.
func mcpVersionGapDeps() mcpversiongap.MainDeps {
	run := func(name string, args []string) (string, string, int, error) {
		var stdout, stderr strings.Builder
		ctx, cancel := context.WithTimeout(context.Background(), mcpversiongap.CmdTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		code := 0
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
			err = nil
		}
		if ctx.Err() == context.DeadlineExceeded {
			err = context.DeadlineExceeded
		}
		return stdout.String(), stderr.String(), code, err
	}

	return mcpversiongap.MainDeps{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		ReadDump: func(path string) (string, error) {
			raw, err := os.ReadFile(path)
			return string(raw), err
		},
		Deps: mcpversiongap.ProbeDeps{
			ResolvePIDs: func(port int) ([]int, string) {
				out, errOut, code, err := run("lsof",
					[]string{"-nP", "-iTCP:" + strconv.Itoa(port), "-sTCP:LISTEN"})
				text, reason := mcpversiongap.RunCmd("lsof", nil, code, out, errOut, err)
				var lsofErr error
				if reason != "" {
					lsofErr = errors.New(reason)
				}
				return mcpversiongap.ResolvePID(port, text, lsofErr)
			},
			ResolveBinary: func(pid int) (string, string) {
				out, errOut, code, err := run("ps", []string{"-o", "comm=", "-p", strconv.Itoa(pid)})
				text, reason := mcpversiongap.RunCmd("ps", nil, code, out, errOut, err)
				var psErr error
				if reason != "" {
					psErr = errors.New(reason)
				}
				return mcpversiongap.ResolveBinary(pid, text, psErr)
			},
			ReadBuildInfo: func(binary string) (mcpversiongap.BuildInfo, string) {
				return mcpversiongap.ReadBuildInfo(binary, "",
					func(b string) (string, error) {
						out, errOut, code, err := run("go", []string{"version", "-m", b})
						text, reason := mcpversiongap.RunCmd("go", nil, code, out, errOut, err)
						if reason != "" {
							return "", errors.New(reason)
						}
						return text, nil
					})
			},
			ReadReleases: func(repo string) ([]string, string) {
				return mcpversiongap.ReadReleases(repo, "",
					func(r string) (string, error) {
						out, errOut, code, err := run("gh",
							[]string{"-R", r, "release", "list", "--limit", "30", "--json", "tagName"})
						text, reason := mcpversiongap.RunCmd("gh", nil, code, out, errOut, err)
						if reason != "" {
							return "", errors.New(reason)
						}
						return text, nil
					})
			},
		},
		Probe: mcpversiongap.Probe,
	}
}

// ensure time stays referenced.
var _ = time.Second
