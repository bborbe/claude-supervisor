// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetscreen

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ExitFailed is the exit code for an unreadable input or a bad invocation.
const ExitFailed = 2

// Run is `fleet-screen --round ROUND [--session SID] [--dir DIR] [--ledger PATH] [--board URL]`
// or `fleet-screen --round ROUND --append-tail FILE [--dir DIR]`.
func Run(argv []string, out, errOut io.Writer) int {
	var round, session, dir, ledgerPath, boardURL, appendTail string

	usage := func(message string) int {
		fmt.Fprintln(errOut, "usage: fleet-screen --round ROUND [--session SID] [--dir DIR] [--ledger PATH] [--board URL] | --round ROUND --append-tail FILE [--dir DIR]")
		fmt.Fprintf(errOut, "fleet-screen: error: %s\n", message)
		return ExitFailed
	}

	for index := 0; index < len(argv); index++ {
		name, inline, inlineSet := strings.Cut(argv[index], "=")
		value := func() (string, bool) {
			if inlineSet {
				return inline, true
			}
			if index+1 >= len(argv) {
				return "", false
			}
			index++
			return argv[index], true
		}
		switch name {
		case "--round":
			read, ok := value()
			if !ok {
				return usage("argument --round: expected one argument")
			}
			round = read
		case "--session":
			read, ok := value()
			if !ok {
				return usage("argument --session: expected one argument")
			}
			session = read
		case "--dir":
			read, ok := value()
			if !ok {
				return usage("argument --dir: expected one argument")
			}
			dir = read
		case "--ledger":
			read, ok := value()
			if !ok {
				return usage("argument --ledger: expected one argument")
			}
			ledgerPath = read
		case "--board":
			read, ok := value()
			if !ok {
				return usage("argument --board: expected one argument")
			}
			boardURL = read
		case "--append-tail":
			read, ok := value()
			if !ok {
				return usage("argument --append-tail: expected one argument")
			}
			appendTail = read
		default:
			return usage("unrecognized argument: " + argv[index])
		}
	}
	if round == "" {
		return usage("argument --round is required")
	}
	if dir == "" {
		dir = filepath.Join(stateHome(), "claude-supervisor", "fleet-handback")
	}
	renderPath := filepath.Join(dir, round+".render")
	screenPath := filepath.Join(dir, round+".screen")

	if appendTail != "" {
		screen, err := os.ReadFile(screenPath)
		if err != nil {
			fmt.Fprintf(errOut, "fleet-screen: cannot read %s: %v\n", screenPath, err)
			return ExitFailed
		}
		render, err := os.ReadFile(renderPath)
		if err != nil {
			fmt.Fprintf(errOut, "fleet-screen: cannot read %s: %v\n", renderPath, err)
			return ExitFailed
		}
		tail, err := os.ReadFile(appendTail)
		if err != nil {
			fmt.Fprintf(errOut, "fleet-screen: cannot read %s: %v\n", appendTail, err)
			return ExitFailed
		}
		newScreen, newRender := AppendTail(string(screen), string(render), string(tail))
		if err := writeFileKeepingMode(screenPath, []byte(newScreen)); err != nil {
			fmt.Fprintf(errOut, "fleet-screen: cannot write %s: %v\n", screenPath, err)
			return ExitFailed
		}
		if err := writeFileKeepingMode(renderPath, []byte(newRender)); err != nil {
			fmt.Fprintf(errOut, "fleet-screen: cannot write %s: %v\n", renderPath, err)
			return ExitFailed
		}
		fmt.Fprintln(out, screenPath)
		return 0
	}

	render, err := os.ReadFile(renderPath)
	if err != nil {
		fmt.Fprintf(errOut, "fleet-screen: cannot read %s: %v\n", renderPath, err)
		return ExitFailed
	}
	if ledgerPath == "" && session != "" {
		ledgerPath = filepath.Join(stateHome(), "claude-supervisor", "open-items", session+".json")
	}
	var items []LedgerItem
	ledgerOK := false
	if ledgerPath != "" {
		if data, readErr := os.ReadFile(ledgerPath); readErr == nil {
			if parsed, parseErr := DecodeLedger(data); parseErr == nil {
				items = parsed.Items
				ledgerOK = true
			}
		}
	}
	boardIDs := fetchBoardIDs(boardURL)
	screen := Render(Input{
		Round:      round,
		RenderPath: renderPath,
		Render:     string(render),
		Ledger:     items,
		LedgerOK:   ledgerOK,
		BoardIDs:   boardIDs,
	})
	if err := writeFileKeepingMode(screenPath, []byte(screen)); err != nil {
		fmt.Fprintf(errOut, "fleet-screen: cannot write %s: %v\n", screenPath, err)
		return ExitFailed
	}
	fmt.Fprintln(out, screenPath)
	return 0
}

// writeFileKeepingMode writes data with the file's existing mode, or 0o600 when the file
// does not exist yet — the render is created by the delegate's Write tool and its mode is
// preserved on the append.
func writeFileKeepingMode(path string, data []byte) error {
	mode := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	return os.WriteFile(path, data, mode)
}

// fetchBoardIDs reads the attention store's open-card list. A nil map means the board
// could not be read, and Render then claims no card.
func fetchBoardIDs(base string) map[string]bool {
	if base == "" {
		base = os.Getenv("ATTENTION_STORE_URL")
	}
	if base == "" {
		base = "http://localhost:18080"
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get(strings.TrimRight(base, "/") + "/api/1.0/attention/board")
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil
	}
	ids, err := DecodeBoardIDs(body)
	if err != nil {
		return nil
	}
	return ids
}

func stateHome() string {
	if v := os.Getenv("XDG_STATE_HOME"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state")
}
