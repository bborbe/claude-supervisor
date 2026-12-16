// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package menufooter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/managerrule"
)

// MainDeps are the CLI's seams.
type MainDeps struct {
	Stdout      io.Writer
	Stderr      io.Writer
	PaneList    func() (map[string]string, string)
	ReadPane    func(string) ([]string, bool)
	Index       func() *fleetboard.VaultIndex
	SessionsDir func() string
	ManagerArm  func(map[string]any, *fleetboard.VaultIndex) string
}

// DefaultMainDeps wires the real system.
func DefaultMainDeps() MainDeps {
	return MainDeps{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		PaneList: func() (map[string]string, string) {
			panes, failure := fleetboard.WeztermPanes(context.Background())
			return panes, string(failure)
		},
		ReadPane: func(paneID string) ([]string, bool) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, "wezterm", "cli", "get-text", "--pane-id", paneID).Output()
			if err != nil {
				return nil, false
			}
			return splitLines(string(out)), true
		},
		Index: func() *fleetboard.VaultIndex {
			return fleetboard.VaultIndexFromDisk(nil)
		},
		SessionsDir: managerrule.SessionsDir,
		ManagerArm:  managerrule.ManagerArm,
	}
}

// Main runs the verb and returns its exit code.
func Main(argv []string, deps MainDeps) int {
	if deps.Stdout == nil {
		deps.Stdout = os.Stdout
	}
	if deps.Stderr == nil {
		deps.Stderr = os.Stderr
	}
	defaults := DefaultMainDeps()
	if deps.PaneList == nil {
		deps.PaneList = defaults.PaneList
	}
	if deps.ReadPane == nil {
		deps.ReadPane = defaults.ReadPane
	}
	if deps.Index == nil {
		deps.Index = defaults.Index
	}
	if deps.SessionsDir == nil {
		deps.SessionsDir = defaults.SessionsDir
	}
	if deps.ManagerArm == nil {
		deps.ManagerArm = defaults.ManagerArm
	}
	fixture := ""
	selfTest := false
	asJSON := false
	for i := 0; i < len(argv); i++ {
		switch argv[i] {
		case "--self-test":
			selfTest = true
		case "--json":
			asJSON = true
		case "--fixture":
			if i+1 >= len(argv) {
				fmt.Fprintln(deps.Stderr, "manager-menu-footer: argument --fixture: expected one argument")
				return 2
			}
			fixture = argv[i+1]
			i++
		default:
			fmt.Fprintf(deps.Stderr, "manager-menu-footer: unrecognized arguments: %s\n", argv[i])
			return 2
		}
	}
	if selfTest {
		ok, lines := SelfTest()
		fmt.Fprintln(deps.Stdout, "manager-menu-footer self-test:")
		fmt.Fprintln(deps.Stdout, strings.Join(lines, "\n"))
		if ok {
			fmt.Fprintln(deps.Stdout, "PASS")
			return 0
		}
		fmt.Fprintln(deps.Stdout, "FAIL")
		return 1
	}
	if fixture != "" {
		raw, err := os.ReadFile(fixture)
		if err != nil {
			if os.IsNotExist(err) {
				fmt.Fprintf(deps.Stderr, "unreadable fixture %s: [Errno 2] No such file or directory: '%s'\n", fixture, fixture)
			} else {
				fmt.Fprintf(deps.Stderr, "unreadable fixture %s: %v\n", fixture, err)
			}
			return 2
		}
		verdict := FooterInLines(splitLines(string(raw)))
		if asJSON {
			payload := struct {
				Fixture string `json:"fixture"`
				Footer  bool   `json:"footer"`
			}{Fixture: fixture, Footer: verdict}
			encoded, _ := jsonNoEscape(payload)
			fmt.Fprintln(deps.Stdout, pySpaceASCII(encoded))
		} else {
			word := "no"
			if verdict {
				word = "yes"
			}
			fmt.Fprintf(deps.Stdout, "fixture %s: footer=%s\n", fixture, word)
		}
		return 0
	}
	rows, unreadable, ok, failure := sweep(deps)
	if !ok {
		fmt.Fprintln(deps.Stderr, paneReadRefusal(failure))
		return 1
	}
	withFooter := 0
	for _, row := range rows {
		if row.Footer == HasFooter {
			withFooter++
		}
	}
	if asJSON {
		type jsonRow struct {
			SessionID string `json:"session_id"`
			Name      string `json:"name"`
			PaneID    string `json:"pane_id"`
			Footer    *bool  `json:"footer"`
		}
		outRows := make([]jsonRow, 0, len(rows))
		for _, row := range rows {
			var footer *bool
			switch row.Footer {
			case HasFooter:
				value := true
				footer = &value
			case NoFooter:
				value := false
				footer = &value
			}
			outRows = append(outRows, jsonRow{
				SessionID: row.SessionID, Name: row.Name, PaneID: row.PaneID, Footer: footer,
			})
		}
		payload := struct {
			ManagerPanes int       `json:"manager_panes"`
			WithFooter   int       `json:"with_footer"`
			Unreadable   int       `json:"unreadable"`
			Rows         []jsonRow `json:"rows"`
		}{ManagerPanes: len(rows), WithFooter: withFooter, Unreadable: unreadable, Rows: outRows}
		fmt.Fprintln(deps.Stdout, pyIndentASCII(payload))
		return 0
	}
	fmt.Fprintf(deps.Stdout, "manager panes read: %d\n", len(rows))
	fmt.Fprintf(deps.Stdout, "  modal footers:    %d   (required: 0)\n", withFooter)
	if unreadable > 0 {
		fmt.Fprintf(deps.Stdout, "  ⚠️ unreadable:    %d   — neither verdict is complete while a pane could not be read\n", unreadable)
	}
	for _, row := range rows {
		if row.Footer == HasFooter {
			fmt.Fprintf(deps.Stdout, "    FOOTER  %s (pane %s)\n", row.Name, row.PaneID)
		}
	}
	return 0
}

func sweep(deps MainDeps) ([]SweepRow, int, bool, string) {
	panes, failure := deps.PaneList()
	if failure != "" || panes == nil {
		return nil, 0, false, failure
	}
	index := deps.Index()
	byTitle := map[string]string{}
	keys := make([]string, 0, len(panes))
	for paneID := range panes {
		keys = append(keys, paneID)
	}
	sort.Strings(keys)
	for _, paneID := range keys {
		title := StripGlyphs(panes[paneID])
		if title == "" {
			continue
		}
		if _, exists := byTitle[title]; !exists {
			byTitle[title] = paneID
		}
	}
	paths, _ := filepath.Glob(filepath.Join(deps.SessionsDir(), "*.json"))
	sort.Strings(paths)
	found := []SweepRow{}
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal(raw, &entry); err != nil || entry == nil {
			continue
		}
		if deps.ManagerArm(entry, index) == "" {
			continue
		}
		sessionID, _ := entry["sessionId"].(string)
		name, _ := entry["name"].(string)
		paneID, ok := byTitle[StripGlyphs(name)]
		if !ok {
			continue
		}
		found = append(found, SweepRow{SessionID: sessionID, Name: name, PaneID: paneID})
	}
	rows, unreadable, ok := Sweep(found, deps.ReadPane)
	return rows, unreadable, ok, ""
}

func paneReadRefusal(failure string) string {
	subject := "manager pane can be proven footer-free"
	consequence := "print a sweep that would read as a clean fleet"
	if failure == "timeout" {
		return fmt.Sprintf("WezTerm pane list slow — neither attempt answered within %d s then %d s, so no %s. The socket is not proven dead; it is too slow to certify. Refusing to %s.",
			int(fleetboard.PaneListTimeout.Seconds()), int(fleetboard.PaneListRetryTimeout.Seconds()), subject, consequence)
	}
	if failure == "" || failure == "unreadable" {
		return fmt.Sprintf("WezTerm pane list unreadable — the mux socket is not answering, so no %s. Refusing to %s.",
			subject, consequence)
	}
	return fmt.Sprintf("WezTerm pane list unreadable (%s) — the read failed for a reason this message does not model, so no %s. Refusing to %s.",
		failure, subject, consequence)
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	if strings.HasSuffix(text, "\n") {
		lines = lines[:len(lines)-1]
	}
	for i, line := range lines {
		lines[i] = strings.TrimSuffix(line, "\r")
	}
	return lines
}

func pySpaceASCII(raw []byte) string {
	var spaced strings.Builder
	inString := false
	escaped := false
	for _, char := range raw {
		if inString {
			spaced.WriteByte(char)
			switch {
			case escaped:
				escaped = false
			case char == '\\':
				escaped = true
			case char == '"':
				inString = false
			}
			continue
		}
		switch char {
		case '"':
			inString = true
			spaced.WriteByte(char)
		case ':', ',':
			spaced.WriteByte(char)
			spaced.WriteByte(' ')
		default:
			spaced.WriteByte(char)
		}
	}
	return escapeNonASCII([]byte(spaced.String()))
}

func pyIndentASCII(value any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return "{}"
	}
	return escapeNonASCII(bytes.TrimRight(buffer.Bytes(), "\n"))
}

func jsonNoEscape(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buffer.Bytes(), "\n"), nil
}

func escapeNonASCII(raw []byte) string {
	var out strings.Builder
	for len(raw) > 0 {
		r, size := utf8.DecodeRune(raw)
		if r == utf8.RuneError && size == 1 {
			out.WriteByte(raw[0])
			raw = raw[1:]
			continue
		}
		raw = raw[size:]
		if r <= 127 {
			out.WriteRune(r)
			continue
		}
		if r <= 0xFFFF {
			fmt.Fprintf(&out, "\\u%04x", r)
			continue
		}
		value := r - 0x10000
		fmt.Fprintf(&out, "\\u%04x\\u%04x", 0xD800+(value>>10), 0xDC00+(value&0x3FF))
	}
	return out.String()
}
