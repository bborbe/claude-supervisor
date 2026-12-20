// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package senddeliverydrill reproduces the swallowed-submit drop and proves it is
// the pane's state, not the text.
//
// The defect: `send_agent_message` returns `{sent: true}` whenever `send-text`
// reaches the pty, whether or not the Enter submitted. A pane that is mid-turn
// still shows an EMPTY composer, so `waitUntilReady` calls it ready, the
// keystrokes land, and the TUI discards the Enter while it is still processing.
//
// The drill produces two transcripts: BUSY (text typed while the pane is
// mid-turn, expected to strand in the composer) and IDLE (the same text typed
// once the pane is idle, expected to submit). Both read the pane back with
// `get-text`, so the verdict is the pane's own state rather than the send's exit
// code — the exact confusion this defect is made of.
//
// ⚠️ It types into the pane, so the pane must be one YOU spawned for this drill
// and will close afterwards. `--i-spawned-this-pane` is required precisely
// because that is not something this package can check: it cannot tell a
// throwaway fixture from the operator's own working session.
//
// Ported from the former Python delivery-drill script; this package and its
// `claude-wrapper send-delivery-drill` subcommand are now the only implementation.
//
// The drill reads and types through the claude-wrapper pane routes
// (`GET /api/1.0/panes`, `GET|POST /api/1.0/panes/{id}/text?scrollback=200`)
// and dials only a loopback `SUPERVISOR_WRAPPER_URL`, falling back to
// `http://localhost:18090` when the value is remote, credentialed or malformed.
package senddeliverydrill

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/paneclient"
)

const (
	// marker prefixes every drill message so a stranded composer is identifiable.
	marker = "SEND-DELIVERY-DRILL"
	// wrapperBaseEnv names the environment variable that overrides the wrapper origin.
	wrapperBaseEnv = "SUPERVISOR_WRAPPER_URL"
	// defaultWrapperBase is the local claude-wrapper daemon.
	defaultWrapperBase = "http://localhost:18090"
	// wrapperTimeout bounds one pane-route call, matching the Python's 20 s budget.
	wrapperTimeout = 20 * time.Second
	// scrollbackLines is how many lines above the visible screen the text read includes.
	scrollbackLines = 200
)

// Panes is the claude-wrapper pane-route surface the drill drives. The real
// implementation is *paneclient.Client; tests substitute a fake.
type Panes interface {
	List(ctx context.Context) ([]paneclient.Pane, error)
	ReadTextScrollback(ctx context.Context, paneID int, scrollback int) (string, error)
	TypeText(ctx context.Context, paneID int, text string) error
}

// Drill is one drill run.
type Drill struct {
	// Panes drives the claude-wrapper pane routes; nil uses the real client.
	Panes Panes
	// Sleep pauses; nil uses time.Sleep.
	Sleep func(time.Duration)
	// Out and Err are the command's streams.
	Out io.Writer
	Err io.Writer
}

// New builds a drill over the claude-wrapper pane routes and the wall clock.
func New() *Drill {
	return &Drill{
		Panes: paneclient.New(wrapperBase(os.Getenv)),
		Sleep: time.Sleep,
		Out:   os.Stdout,
		Err:   os.Stderr,
	}
}

// wrapperBase resolves the claude-wrapper origin for the drill: a loopback-only
// http(s) origin from SUPERVISOR_WRAPPER_URL, else the default localhost base.
// A remote, credentialed or malformed value is rejected rather than dialed.
func wrapperBase(getenv func(string) string) string {
	raw := strings.TrimSpace(getenv(wrapperBaseEnv))
	if raw == "" {
		raw = defaultWrapperBase
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return defaultWrapperBase
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return defaultWrapperBase
	}
	switch strings.ToLower(parsed.Hostname()) {
	case "localhost", "127.0.0.1", "::1":
		return parsed.Scheme + "://" + parsed.Host
	default:
		return defaultWrapperBase
	}
}

// Result is one run's transcript.
type Result struct {
	Label         string   `json:"label"`
	ExitCode      int      `json:"exit_code"`
	ComposerAfter *string  `json:"composer_after"`
	Cleared       *bool    `json:"cleared"`
	Stranded      bool     `json:"stranded"`
	TextVisible   bool     `json:"text_visible"`
	BeforeTail    []string `json:"before_tail"`
	AfterTail     []string `json:"after_tail"`
}

// Run parses the flags, runs both transcripts and returns the exit code.
func (d *Drill) Run(args []string) int {
	opts, code := d.parseFlags(args)
	if code != 0 {
		return code
	}
	if opts["i-spawned-this-pane"] != "true" {
		fmt.Fprintln(d.Out, "REFUSED: pass --i-spawned-this-pane to affirm you spawned this pane for the "+
			"drill. It types into the pane, so it must never target a live working session.")
		return 2
	}
	paneID := opts["pane-id"]
	if !d.paneExists(paneID) {
		fmt.Fprintf(d.Out, "FAIL: pane %s does not exist — an unreadable pane is not a clean one\n", paneID)
		return 2
	}
	busyWait, _ := strconv.ParseFloat(firstNonEmpty(opts["busy-wait"], "1.5"), 64)
	prime := opts["prime"]
	if prime == "" {
		prime = "Count slowly from 1 to 40, one number per line."
	}

	fmt.Fprintf(d.Out, "pane %s: BUSY run (Enter raced against an in-flight turn)\n", paneID)
	busy := d.run(paneID, "busy", busyWait, prime)
	fmt.Fprintf(d.Out, "pane %s: IDLE run (same text, pane settled)\n", paneID)
	idle := d.run(paneID, "idle", 0, "")

	fmt.Fprintln(d.Out)
	for _, r := range []Result{busy, idle} {
		fmt.Fprintf(d.Out, "[%s] exit=%d cleared=%v stranded=%v text_visible=%v\n",
			r.Label, r.ExitCode, boolPtrText(r.Cleared), r.Stranded, r.TextVisible)
		fmt.Fprintf(d.Out, "   composer after: %s\n", quoted(r.ComposerAfter))
	}

	reproduced := busy.ExitCode == 0 && busy.Stranded
	controlOK := idle.ExitCode == 0 && idle.Cleared != nil && *idle.Cleared && !idle.Stranded
	fmt.Fprintln(d.Out)
	switch {
	case reproduced && controlOK:
		fmt.Fprintln(d.Out, "RESULT: REPRODUCED — busy run returned exit 0 with the text still in the "+
			"composer; idle run submitted. The condition is the pane's turn state.")
	case reproduced:
		fmt.Fprintln(d.Out, "RESULT: PARTIAL — busy run stranded, but the idle control did not submit; "+
			"the run is not yet evidence (a probe that cannot pass proves nothing).")
	default:
		fmt.Fprintln(d.Out, "RESULT: NOT REPRODUCED — the busy run did not strand. Do not record this "+
			"as evidence; raise --busy-wait and retry.")
	}

	if out := opts["out"]; out != "" {
		encoded, err := json.MarshalIndent([]Result{busy, idle}, "", "  ")
		if err == nil {
			if writeErr := os.WriteFile(out, encoded, 0o644); writeErr == nil {
				fmt.Fprintf(d.Out, "transcripts: %s\n", out)
			}
		}
	}
	if reproduced && controlOK {
		return 0
	}
	return 1
}

// run performs one transcript.
func (d *Drill) run(paneID, label string, settle float64, prime string) Result {
	if prime != "" {
		fmt.Fprintf(d.Out, "   priming a turn: %q\n", prime)
		d.typeAndEnter(paneID, prime)
		if settle > 0 {
			fmt.Fprintf(d.Out, "   waiting %gs so the turn is in flight...\n", settle)
			d.Sleep(time.Duration(settle * float64(time.Second)))
		}
	}
	before, _ := d.paneText(paneID)
	text := marker + " " + label
	code := d.typeAndEnter(paneID, text)
	fmt.Fprintf(d.Out, "   send-text exit: %d (0 = keystrokes reached the pty)\n", code)
	composer, cleared := d.observe(paneID, 6)
	after, _ := d.paneText(paneID)
	stranded := composer != nil && *composer != "" && strings.Contains(*composer, marker)
	return Result{
		Label:         label,
		ExitCode:      code,
		ComposerAfter: composer,
		Cleared:       cleared,
		Stranded:      stranded,
		TextVisible:   after != "" && strings.Contains(after, text),
		BeforeTail:    tail(before, 3),
		AfterTail:     tail(after, 3),
	}
}

// composerFromText returns the last line drawn with the prompt glyph — the same
// rule as server/tab.mjs.
func composerFromText(text string) *string {
	lines := strings.Split(text, "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		if strings.HasPrefix(lines[index], "❯") {
			trimmed := strings.TrimSpace(strings.TrimPrefix(lines[index], "❯"))
			return &trimmed
		}
	}
	return nil
}

// paneText reads the pane's text including a scrollback window.
func (d *Drill) paneText(paneID string) (string, bool) {
	id, err := strconv.Atoi(paneID)
	if err != nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), wrapperTimeout)
	defer cancel()
	text, err := d.Panes.ReadTextScrollback(ctx, id, scrollbackLines)
	if err != nil {
		return "", false
	}
	return text, true
}

// composer reads the pane's composer.
func (d *Drill) composer(paneID string) *string {
	text, ok := d.paneText(paneID)
	if !ok {
		return nil
	}
	return composerFromText(text)
}

// paneExists reports whether the pane is listed.
func (d *Drill) paneExists(paneID string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), wrapperTimeout)
	defer cancel()
	panes, err := d.Panes.List(ctx)
	if err != nil {
		return false
	}
	for _, pane := range panes {
		if strconv.Itoa(pane.PaneID) == paneID {
			return true
		}
	}
	return false
}

// typeAndEnter frames the message with \r and pushes it in one write, with no
// activation — the send reaches a background tab.
func (d *Drill) typeAndEnter(paneID, text string) int {
	id, err := strconv.Atoi(paneID)
	if err != nil {
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), wrapperTimeout)
	defer cancel()
	if err := d.Panes.TypeText(ctx, id, text+"\r"); err != nil {
		return 1
	}
	return 0
}

// observe watches for the submit: the composer clears and the text leaves the
// input box.
func (d *Drill) observe(paneID string, seconds float64) (*string, *bool) {
	deadline := time.Now().Add(time.Duration(seconds * float64(time.Second)))
	for time.Now().Before(deadline) {
		c := d.composer(paneID)
		if c == nil {
			return nil, nil
		}
		if *c == "" {
			cleared := true
			return c, &cleared
		}
		d.Sleep(250 * time.Millisecond)
	}
	cleared := false
	return d.composer(paneID), &cleared
}

// parseFlags is a small argparse-shaped parser.
func (d *Drill) parseFlags(args []string) (map[string]string, int) {
	valueFlags := map[string]bool{"pane-id": true, "busy-wait": true, "prime": true, "out": true}
	boolFlags := map[string]bool{"i-spawned-this-pane": true}
	out := make(map[string]string, 5)
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if !strings.HasPrefix(arg, "--") {
			fmt.Fprintf(d.Err, "send-delivery-drill: unexpected argument %q\n", arg)
			return nil, 2
		}
		name := strings.TrimPrefix(arg, "--")
		value := ""
		if eq := strings.IndexByte(name, '='); eq >= 0 {
			value = name[eq+1:]
			name = name[:eq]
		}
		switch {
		case boolFlags[name]:
			out[name] = "true"
		case valueFlags[name]:
			if value == "" {
				if index+1 >= len(args) {
					fmt.Fprintf(d.Err, "send-delivery-drill: --%s expects a value\n", name)
					return nil, 2
				}
				index++
				value = args[index]
			}
			out[name] = value
		default:
			fmt.Fprintf(d.Err, "send-delivery-drill: unknown option --%s\n", name)
			return nil, 2
		}
	}
	if out["pane-id"] == "" {
		fmt.Fprintln(d.Err, "send-delivery-drill: --pane-id is required")
		return nil, 2
	}
	return out, 0
}

// tail returns the last n lines of text.
func tail(text string, n int) []string {
	lines := strings.Split(text, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// boolPtrText renders a *bool as true/false/<nil>.
func boolPtrText(value *bool) string {
	if value == nil {
		return "<nil>"
	}
	return strconv.FormatBool(*value)
}

// quoted renders a *string as a Go-quoted literal or <nil>.
func quoted(value *string) string {
	if value == nil {
		return "<nil>"
	}
	return strconv.Quote(*value)
}

// firstNonEmpty returns the first non-empty string.
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
