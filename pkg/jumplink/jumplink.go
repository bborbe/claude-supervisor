// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package jumplink emits a clickable jump target for a pane id — the Go port of
// `scripts/jump-link.py`.
//
// It prints one line: a clickable `http://<host>:<port>/jump?pane=<N>&t=<token>`
// URL when the local fleet-jump server is configured (a readable token file),
// or the literal `/supervisor:jump <N>` fallback when it is not. Every failure
// path degrades to the fallback rather than printing a broken URL.
package jumplink

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultTokenPath is where the fleet-jump server's token lives (0600).
	DefaultTokenPath = "~/.claude/secrets/jump-token"
	// DefaultPort is the fleet-jump server's port.
	DefaultPort = 1337
	// DefaultHost is the fleet-jump server's host.
	DefaultHost = "127.0.0.1"
)

// hostRe is a hostname or IPv4 literal. Deliberately narrow: this value goes
// into a URL unencoded, so anything outside this set is discarded for the
// default rather than emitted.
var hostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)

// leadingGlyphs are the status glyphs wezterm shows before a session name.
var leadingGlyphs = []string{"✳", "◐", "◑", "⏺", "✻", "✽", "·", "●", "○"}

// Deps are the inputs a render reads, injected so the rules are testable.
type Deps struct {
	Getenv    func(string) string
	ReadFile  func(string) (string, error)
	PaneTitle func(pane string) (string, bool)
	HomeDir   func() (string, error)
}

// DefaultDeps reads the real environment, the real token file and the real
// WezTerm pane list.
func DefaultDeps() Deps {
	return Deps{
		Getenv: os.Getenv,
		ReadFile: func(path string) (string, error) {
			data, err := os.ReadFile(path)
			if err != nil {
				return "", err
			}
			return string(data), nil
		},
		PaneTitle: WeztermPaneTitle,
		HomeDir:   os.UserHomeDir,
	}
}

// Render returns the one-line jump target for pane.
//
// With no readable token it returns the `/supervisor:jump <pane>` fallback.
// With label true it prefixes the pane's title: `jump: <title> — <link>`.
func Render(deps Deps, pane string, label bool) string {
	fallback := "/supervisor:jump " + pane

	tokenPath := deps.Getenv("JUMP_TOKEN_PATH")
	if tokenPath == "" {
		tokenPath = DefaultTokenPath
	}
	tokenPath = expandHome(deps, tokenPath)

	host := deps.Getenv("JUMP_HOST")
	if !hostRe.MatchString(host) {
		host = DefaultHost
	}
	port := DefaultPort
	if raw := deps.Getenv("JUMP_PORT"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed >= 1 && parsed <= 65535 {
			port = parsed
		}
	}

	token := ""
	if deps.ReadFile != nil {
		if data, err := deps.ReadFile(tokenPath); err == nil {
			token = strings.TrimSpace(data)
		}
	}
	if token == "" {
		return fallback
	}

	query := url.Values{"pane": {pane}, "t": {token}}.Encode()
	link := "http://" + host + ":" + strconv.Itoa(port) + "/jump?" + query
	if !label {
		return link
	}
	if deps.PaneTitle != nil {
		if title, ok := deps.PaneTitle(pane); ok && title != "" {
			return "jump: " + title + " — " + link
		}
	}
	return "jump: " + link
}

// Main is the CLI: `jump-link <pane-id> [--label]`, returning the exit code.
func Main(args []string, stdout, stderr io.Writer, deps Deps) int {
	label := false
	rest := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == "--label" {
			label = true
			continue
		}
		rest = append(rest, arg)
	}
	if len(rest) != 1 {
		fmt.Fprintln(stderr, "usage: jump-link.py <pane-id> [--label]")
		return 2
	}
	pane := rest[0]
	if !isDigits(pane) {
		fmt.Fprintln(stderr, "jump-link: pane id must be an integer")
		return 2
	}
	fmt.Fprintln(stdout, Render(deps, pane, label))
	return 0
}

// WeztermPaneTitle returns the pane's cleaned title, or ok=false when the pane
// cannot be read. A label is a nicety, never a gate: every error is ok=false.
func WeztermPaneTitle(pane string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, "wezterm", "cli", "list", "--format", "json").Output()
	if err != nil {
		return "", false
	}
	var panes []map[string]any
	if err := json.Unmarshal(raw, &panes); err != nil {
		return "", false
	}
	for _, entry := range panes {
		if fmt.Sprint(entry["pane_id"]) != pane {
			continue
		}
		title, _ := entry["title"].(string)
		return CleanTitle(title), true
	}
	return "", false
}

// CleanTitle strips the leading status glyph and trims; an empty title becomes
// "(untitled)".
func CleanTitle(title string) string {
	text := strings.TrimSpace(title)
	for _, glyph := range leadingGlyphs {
		if strings.HasPrefix(text, glyph) {
			text = strings.TrimSpace(text[len(glyph):])
			break
		}
	}
	if text == "" {
		return "(untitled)"
	}
	return text
}

func expandHome(deps Deps, path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	if deps.HomeDir == nil {
		return path
	}
	home, err := deps.HomeDir()
	if err != nil || home == "" {
		return path
	}
	if path == "~" {
		return home
	}
	return home + path[1:]
}

func isDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
