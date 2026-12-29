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
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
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
	sid        string
	pid        int
	rawPID     string
	entrypoint string
	cwd        string
}

// terminal is what the exit ends: a dtach session with the panes showing it, or
// the one pane of a session that runs in WezTerm directly.
type terminal struct {
	pid      int
	socket   string // "" outside dtach
	panes    []string
	headless bool
	isCaller bool // the session's process is the claude running this command
	cwd      string
	sharers  int // other live sessions in the same cwd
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

// registryRecords returns every registry entry. One session can have several: a
// crash leaves its entry behind.
func (d Deps) registryRecords() []record {
	dir := firstNonEmpty(d.Getenv("SESSIONS_DIR"), filepath.Join(d.Home, ".claude", "sessions"))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var records []record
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
			CWD        string          `json:"cwd"`
		}
		if json.Unmarshal(raw, &row) != nil {
			continue
		}
		pid, err := strconv.Atoi(string(row.PID))
		if err != nil {
			pid = 0
		}
		records = append(records, record{
			sid: row.SessionID, pid: pid, rawPID: string(row.PID),
			entrypoint: strings.TrimSpace(row.Entrypoint), cwd: strings.TrimSpace(row.CWD),
		})
	}
	return records
}

// sharers counts the other sessions with a running process in own's directory.
func sharers(all []record, own record, procs pkg.DtachSnapshot) int {
	running := make(map[int]bool, len(procs))
	for _, proc := range procs {
		running[proc.PID] = true
	}
	others := map[string]bool{}
	for _, rec := range all {
		if rec.sid != own.sid && rec.cwd == own.cwd && running[rec.pid] {
			others[rec.sid] = true
		}
	}
	return len(others)
}

// callerPID returns the claude process that runs this command: the nearest one above
// pid, 0 when there is none. Nearest matters: a claude started from another
// session's shell has that session above it too, and must not end it.
func callerPID(procs pkg.DtachSnapshot, registered map[int]bool, pid int) int {
	byPID := make(map[int]pkg.DtachProc, len(procs))
	for _, proc := range procs {
		byPID[proc.PID] = proc
	}
	seen := map[int]bool{}
	for pid > 1 && !seen[pid] {
		seen[pid] = true
		command, _, _ := strings.Cut(byPID[pid].Args, " ")
		if registered[pid] || filepath.Base(command) == "claude" {
			return pid
		}
		pid = byPID[pid].PPID
	}
	return 0
}

var paneIDPattern = regexp.MustCompile(`^[0-9]+$`)

// resolveTerminal names what this session's exit ends, or why nothing may be
// ended. Every unreadable input refuses.
func (d Deps) resolveTerminal(ctx context.Context, sid string) (terminal, string) {
	envPane := strings.TrimSpace(d.Getenv("WEZTERM_PANE"))
	if envPane != "" && !paneIDPattern.MatchString(envPane) {
		// The value reaches `wezterm cli kill-pane` as an argument; a non-numeric
		// one could be read as a flag.
		return terminal{}, fmt.Sprintf("$WEZTERM_PANE is not a pane id ('%s')", envPane)
	}
	all := d.registryRecords()
	registered := make(map[int]bool, len(all))
	var records []record
	for _, rec := range all {
		registered[rec.pid] = true
		if rec.sid == sid {
			records = append(records, rec)
		}
	}
	if len(records) == 0 {
		return terminal{}, "no session-registry entry for this session — nothing ties it to a process"
	}
	procs, err := d.Processes(ctx)
	if err != nil {
		return terminal{}, fmt.Sprintf("the process table is unreadable (%v) — nothing proves which terminal this session owns", err)
	}
	caller := callerPID(procs, registered, d.SelfPID)
	rec := records[0]
	for _, candidate := range records {
		if candidate.pid == caller {
			rec = candidate
		}
	}
	if rec.pid <= 0 {
		return terminal{}, fmt.Sprintf("the registry entry carries no usable pid (%s)", orNone(rec.rawPID))
	}
	panes, err := d.Panes(ctx)
	if err != nil {
		d.warn(fmt.Sprintf("wezterm pane list unreadable (%v) — no pane is proven", err))
		panes = nil
	}
	target := terminal{
		pid: rec.pid, headless: rec.entrypoint == headlessEntrypoint, isCaller: rec.pid == caller,
		cwd: rec.cwd, sharers: sharers(all, rec, procs),
	}
	// A session dtach holds always runs on dtach's pty. A claude started from its
	// shell has no tty, so requiring one is a second guard behind the strict walk.
	if !target.headless && ttyOf(procs, rec.pid) != "" {
		if socket := procs.OwnSocketForPID(rec.pid); socket != "" {
			// The socket is the ownership proof. `$WEZTERM_PANE` is not consulted:
			// it names the tab the session was started in, which may be gone or
			// reused, while the clients on the socket are the tabs showing it now.
			target.socket = socket
			target.panes = panesOnTTYs(panes, procs.ClientTTYs(socket))
			return target, ""
		}
	}
	pane, refusal := ownPane(envPane, rec.pid, procs, panes)
	target.panes = []string{pane}
	return target, refusal
}

// ownPane resolves the pane of a session that runs in a WezTerm pane without dtach. The
// proof is the tty: the pane's must be the pid's own controlling tty.
//
// A registry entry proves nothing here. A headless worker has a pid and an entry
// too, and inherits its spawner's `$WEZTERM_PANE`; it has no controlling tty, so
// it never matches.
func ownPane(envPane string, pid int, procs pkg.DtachSnapshot, panes []Pane) (pane, refusal string) {
	own := ttyOf(procs, pid)
	if envPane == "" {
		// The variable can be missing in a real tab, so derive the pane.
		derived := panesOnTTYs(panes, []string{own})
		if own == "" || len(derived) == 0 {
			return "", "$WEZTERM_PANE is unset and no pane carries this session's controlling tty" +
				" — this session owns no WezTerm pane"
		}
		return derived[0], ""
	}
	paneTTY := ""
	for _, row := range panes {
		if strconv.Itoa(row.ID) == envPane {
			paneTTY = normTTY(row.TTY)
		}
	}
	notOwned := fmt.Sprintf("pane %s is not owned by this session — ", envPane)
	switch {
	case paneTTY == "":
		return "", notOwned + "wezterm lists no tty for it"
	case own == "":
		return "", notOwned + fmt.Sprintf("pid %d has no controlling tty "+
			"(a headless worker inherits its spawner's $WEZTERM_PANE; killing it would close that tab)", pid)
	case own != paneTTY:
		return "", notOwned + fmt.Sprintf("pane tty %s, pid %d tty %s", paneTTY, pid, own)
	}
	return envPane, ""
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
	// --no-auto-start: without it a vanished WezTerm socket makes every call spawn
	// a stray wezterm-mux-server that then answers as the pane source (pkg/pane_driver.go).
	out, err := exec.CommandContext(runCtx, "wezterm", "cli", "--no-auto-start", "list", "--format", "json").Output()
	if err != nil {
		return nil, errors.Wrap(ctx, err, "wezterm cli list failed")
	}
	var panes []Pane
	if err := json.Unmarshal(out, &panes); err != nil {
		return nil, errors.Wrap(ctx, err, "parse wezterm pane list failed")
	}
	return panes, nil
}

// terminate ends the session's process, then lets this one live on long enough to
// close the tab: claude takes its running commands down with it.
func terminate(ctx context.Context, pid int) bool {
	signal.Ignore(syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT, syscall.SIGPIPE)
	_, _ = syscall.Setsid() // fails only when already a group leader
	return managerfleet.TerminateSession(ctx, pid)
}

func killPane(ctx context.Context, paneID string) error {
	runCtx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	// #nosec G204 -- paneID is digits only: matched above or printed from an int.
	if err := exec.CommandContext(runCtx, "wezterm", "cli", "--no-auto-start", "kill-pane", "--pane-id", paneID).Run(); err != nil {
		return errors.Wrapf(ctx, err, "wezterm cli kill-pane %s failed", paneID)
	}
	return nil
}
