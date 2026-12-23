// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package selfexit

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// commandTimeout bounds one wezterm call.
const commandTimeout = 10 * time.Second

// Pane is one row of `wezterm cli list --format json`.
type Pane struct {
	ID  int    `json:"pane_id"`
	TTY string `json:"tty_name"`
}

// record is a session's registry entry, reduced to what the exit reads.
type record struct {
	found      bool
	pid        int
	rawPID     string
	Entrypoint string
}

// terminal is what the exit ends: a dtach session with the panes showing it, or
// the one pane of a session that runs in WezTerm directly.
type terminal struct {
	socket string
	panes  []string
}

func (t terminal) String() string {
	where := "no pane"
	if len(t.panes) > 0 {
		where = "pane " + strings.Join(t.panes, ", pane ")
	}
	if t.socket != "" {
		where += ", dtach session " + t.socket
	}
	return where
}

// registryRecord returns the registry entry whose `sessionId` is sid.
func (d Deps) registryRecord(sid string) record {
	dir := firstNonEmpty(d.Getenv("SESSIONS_DIR"), filepath.Join(d.Home, ".claude", "sessions"))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return record{}
	}
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name())) // #nosec G304 -- a listed registry entry
		if err != nil {
			continue
		}
		var row struct {
			SessionID  string          `json:"sessionId"`
			PID        json.RawMessage `json:"pid"`
			Entrypoint string          `json:"entrypoint"`
		}
		if json.Unmarshal(raw, &row) != nil || row.SessionID != sid {
			continue
		}
		pid, err := strconv.Atoi(string(row.PID))
		if err != nil {
			pid = 0
		}
		return record{
			found: true, pid: pid, rawPID: string(row.PID),
			Entrypoint: strings.TrimSpace(row.Entrypoint),
		}
	}
	return record{}
}

var paneIDPattern = regexp.MustCompile(`^[0-9]+$`)

// resolveTerminal names what this session's exit ends, or why nothing may be
// ended. Every unreadable input refuses.
func (d Deps) resolveTerminal(ctx context.Context, rec record) (terminal, string) {
	envPane := strings.TrimSpace(d.Getenv("WEZTERM_PANE"))
	if envPane != "" && !paneIDPattern.MatchString(envPane) {
		// The value reaches `wezterm cli kill-pane` as an argument; a non-numeric
		// one could be read as a flag.
		return terminal{}, fmt.Sprintf("$WEZTERM_PANE is not a pane id ('%s')", envPane)
	}
	if !rec.found {
		return terminal{}, "no session-registry entry for this session — nothing ties it to a process"
	}
	if rec.pid <= 0 {
		return terminal{}, fmt.Sprintf("the registry entry carries no usable pid (%s)", orNone(rec.rawPID))
	}
	procs, err := d.Processes(ctx)
	if err != nil {
		return terminal{}, fmt.Sprintf("the process table is unreadable (%v) — nothing proves which terminal this session owns", err)
	}
	panes, err := d.Panes(ctx)
	if err != nil {
		panes = nil
	}
	if rec.Entrypoint != headlessEntrypoint {
		if socket := procs.OwnSocketForPID(rec.pid); socket != "" {
			// The socket is the ownership proof. `$WEZTERM_PANE` is not consulted:
			// it names the tab the session was started in, which may be gone or
			// reused, while the clients on the socket are the tabs showing it now.
			return terminal{socket: socket, panes: panesOnTTYs(panes, procs.ClientTTYs(socket))}, ""
		}
	}
	return paneTerminal(envPane, rec.pid, procs, panes)
}

// paneTerminal resolves a session that runs in a WezTerm pane without dtach. The
// proof is the tty: the pane's must be the pid's own controlling tty.
//
// A registry entry proves nothing here. A headless worker has a pid and an entry
// too, and inherits its spawner's `$WEZTERM_PANE`; it has no controlling tty, so
// it never matches.
func paneTerminal(envPane string, pid int, procs pkg.DtachSnapshot, panes []Pane) (terminal, string) {
	own := ttyOf(procs, pid)
	if envPane == "" {
		// The variable can be missing in a real tab, so derive the pane.
		derived := panesOnTTYs(panes, []string{own})
		if own == "" || len(derived) == 0 {
			return terminal{}, "$WEZTERM_PANE is unset and no pane carries this session's controlling tty" +
				" — this session owns no WezTerm pane"
		}
		return terminal{panes: derived[:1]}, ""
	}
	paneTTY := ""
	for _, pane := range panes {
		if strconv.Itoa(pane.ID) == envPane {
			paneTTY = normTTY(pane.TTY)
		}
	}
	notOwned := fmt.Sprintf("pane %s is not owned by this session — ", envPane)
	switch {
	case paneTTY == "":
		return terminal{}, notOwned + "wezterm lists no tty for it"
	case own == "":
		return terminal{}, notOwned + fmt.Sprintf("pid %d has no controlling tty "+
			"(a headless worker inherits its spawner's $WEZTERM_PANE; killing it would close that tab)", pid)
	case own != paneTTY:
		return terminal{}, notOwned + fmt.Sprintf("pane tty %s, pid %d tty %s", paneTTY, pid, own)
	}
	return terminal{panes: []string{envPane}}, ""
}

func ttyOf(procs pkg.DtachSnapshot, pid int) string {
	for _, proc := range procs {
		if proc.PID == pid {
			return normTTY(proc.TTY)
		}
	}
	return ""
}

func panesOnTTYs(panes []Pane, ttys []string) []string {
	var ids []string
	for _, pane := range panes {
		if tty := normTTY(pane.TTY); tty != "" && slices.Contains(ttys, tty) {
			ids = append(ids, strconv.Itoa(pane.ID))
		}
	}
	return ids
}

// normTTY spells a tty as `/dev/ttysNNN`; "" when there is none.
func normTTY(value string) string {
	value = strings.TrimSpace(value)
	switch value {
	case "", "?", "??", "-":
		return ""
	}
	if strings.HasPrefix(value, "/dev/") {
		return value
	}
	return "/dev/" + value
}

func listPanes(ctx context.Context) ([]Pane, error) {
	runCtx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	out, err := exec.CommandContext(runCtx, "wezterm", "cli", "list", "--format", "json").Output()
	if err != nil {
		return nil, errors.Wrap(ctx, err, "wezterm cli list failed")
	}
	var panes []Pane
	if err := json.Unmarshal(out, &panes); err != nil {
		return nil, errors.Wrap(ctx, err, "parse wezterm pane list failed")
	}
	return panes, nil
}

func killPane(ctx context.Context, paneID string) error {
	runCtx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	// #nosec G204 -- paneID is digits only: matched above or printed from an int.
	if err := exec.CommandContext(runCtx, "wezterm", "cli", "kill-pane", "--pane-id", paneID).Run(); err != nil {
		return errors.Wrapf(ctx, err, "wezterm cli kill-pane %s failed", paneID)
	}
	return nil
}
