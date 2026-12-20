// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"encoding/json"
	"flag"
	"io"
	"os"
	"strconv"

	"github.com/bborbe/claude-supervisor/pkg/paneclient"
)

// `claude-wrapper pane-list` and `claude-wrapper pane-text` — read-only helpers over
// the claude-wrapper pane routes.
//
// They exist so a read-only session (the gate-relay-read agent) can list and read
// panes without holding a grant that can also POST into one: the subcommand fixes
// the HTTP method, where a curl prefix grant cannot.

// init registers the helpers with the subcommand dispatcher.
func init() {
	registerSubcommand("pane-list", func(argv []string) int {
		return runPaneList(argv, os.Stdout, os.Stderr)
	})
	registerSubcommand("pane-text", func(argv []string) int {
		return runPaneText(argv, os.Stdout, os.Stderr)
	})
}

// runPaneList prints the live panes as the route's JSON envelope.
func runPaneList(argv []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("pane-list", flag.ContinueOnError)
	fs.SetOutput(errOut)
	if err := fs.Parse(argv); err != nil {
		return 2
	}
	ctx, cancel := signalContext()
	defer cancel()
	panes, err := paneclient.FromEnv().List(ctx)
	if err != nil {
		_, _ = io.WriteString(errOut, "pane-list: "+err.Error()+"\n")
		return 1
	}
	encoded, err := json.Marshal(map[string]any{"panes": panes})
	if err != nil {
		_, _ = io.WriteString(errOut, "pane-list: "+err.Error()+"\n")
		return 1
	}
	_, _ = out.Write(append(encoded, '\n'))
	return 0
}

// runPaneText prints the pane's visible text (with escapes when --escapes is set),
// or a dtach-wrapped session's text when --socket is given — the get-text path
// for a detached session with no pane.
func runPaneText(argv []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("pane-text", flag.ContinueOnError)
	fs.SetOutput(errOut)
	paneID := fs.String("pane-id", "", "pane id to read")
	socket := fs.String("socket", "", "dtach socket to read (a detached dtach-wrapped session)")
	escapes := fs.Bool("escapes", false, "keep SGR/OSC escapes")
	if err := fs.Parse(argv); err != nil {
		return 2
	}
	if *socket != "" {
		ctx, cancel := signalContext()
		defer cancel()
		text, err := paneclient.FromEnv().DtachReadText(ctx, *socket)
		if err != nil {
			_, _ = io.WriteString(errOut, "pane-text: "+err.Error()+"\n")
			return 1
		}
		_, _ = io.WriteString(out, text)
		return 0
	}
	if *paneID == "" {
		_, _ = io.WriteString(errOut, "pane-text: --pane-id or --socket is required\n")
		return 2
	}
	id, err := strconv.Atoi(*paneID)
	if err != nil {
		_, _ = io.WriteString(errOut, "pane-text: pane id "+*paneID+" is not an integer\n")
		return 2
	}
	ctx, cancel := signalContext()
	defer cancel()
	text, err := paneclient.FromEnv().ReadText(ctx, id, *escapes)
	if err != nil {
		_, _ = io.WriteString(errOut, "pane-text: "+err.Error()+"\n")
		return 1
	}
	_, _ = io.WriteString(out, text)
	return 0
}
