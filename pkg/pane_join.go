// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os/exec"
	"strconv"
	"strings"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/paneclient"
)

// PaneJoiner resolves a session's pid to the WezTerm pane its terminal is
// attached to.
//
// This is the one piece claude-wrapper did not have. The registry is keyed by pid
// and WezTerm is keyed by pane id, and the tty is the only value both carry — so
// the join is pid → tty (`ps`) → pane (the claude-wrapper pane list). Ported from
// the former `plugin-version-census` script's `wezterm_panes` / `_pid_ttys` / `panes_for_pids`.
type PaneJoiner interface {
	// PanesForPIDs returns {pid: pane id} for every pid whose tty has a pane.
	//
	// A read failure is an error, never an empty map: collapsing the two would
	// report "this fleet has no panes" for a wezterm that is merely unreachable,
	// which is a measurement the caller cannot tell from a real empty fleet.
	PanesForPIDs(ctx context.Context, pids []int) (map[int]string, error)
}

// NewWeztermPaneJoiner creates a PaneJoiner over the claude-wrapper pane list
// route. The bin argument is retained for the callers' signature and is unused:
// the wrapper is the single owner of the WezTerm CLI.
func NewWeztermPaneJoiner(_ string) PaneJoiner {
	return &weztermPaneJoiner{}
}

type weztermPaneJoiner struct{}

// PanesForPIDs performs the reads and the join.
//
// Two joins, because a dtach-wrapped session has no tty shared with its pane:
// the direct pid → tty → pane join covers a plain pane-backed session, and the
// dtach join (pid → parent dtach server argv → socket; pane tty → dtach attach
// client argv → socket) covers a dtach-wrapped one, whose claude runs on the
// pty the dtach server allocated rather than on the pane's tty.
func (j *weztermPaneJoiner) PanesForPIDs(
	ctx context.Context,
	pids []int,
) (map[int]string, error) {
	panes, err := j.panes(ctx)
	if err != nil {
		return nil, err
	}
	ttys, err := pidTTYs(ctx, pids)
	if err != nil {
		return nil, err
	}
	joined := JoinPanes(panes, ttys)
	snap, err := ReadDtachSnapshot(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read process table for dtach sessions failed")
	}
	for pid, paneID := range JoinDtachPanes(panes, snap, pids) {
		if _, ok := joined[pid]; !ok {
			joined[pid] = paneID
		}
	}
	return joined, nil
}

// panes returns {pane id: tty name} from the claude-wrapper pane list route.
func (j *weztermPaneJoiner) panes(ctx context.Context) (map[string]string, error) {
	list, err := paneclient.FromEnv().List(ctx)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "pane list read failed")
	}
	return paneRecordsToMap(list), nil
}

// paneRecordsToMap reads the `pane_id` / `tty_name` pairs out of the route's
// listing.
func paneRecordsToMap(rows []paneclient.Pane) map[string]string {
	panes := make(map[string]string, len(rows))
	for _, row := range rows {
		paneID := strconv.Itoa(row.PaneID)
		if paneID == "" {
			continue
		}
		panes[paneID] = row.TTYName
	}
	return panes
}

// pidTTYs returns {pid: tty} from `ps`, with the `/dev/` prefix removed so the
// two halves compare on the same string.
func pidTTYs(ctx context.Context, pids []int) (map[int]string, error) {
	if len(pids) == 0 {
		return map[int]string{}, nil
	}
	args := make([]string, 0, len(pids)+2)
	args = append(args, "-o", "pid=,tty=", "-p")
	values := make([]string, 0, len(pids))
	for _, pid := range pids {
		values = append(values, strconv.Itoa(pid))
	}
	args = append(args, strings.Join(values, ","))
	// #nosec G204 -- the arguments are numeric pids this package read from the
	// registry, and `ps` is a fixed binary path.
	output, err := exec.CommandContext(ctx, "ps", args...).Output()
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "ps failed")
	}
	return parsePIDTTYs(string(output)), nil
}

// parsePIDTTYs reads `pid tty` pairs from `ps -o pid=,tty=` output.
func parsePIDTTYs(output string) map[int]string {
	ttys := map[int]string{}
	for line := range strings.SplitSeq(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil {
			continue
		}
		ttys[pid] = strings.TrimPrefix(fields[1], "/dev/")
	}
	return ttys
}

// JoinPanes returns {pid: pane id} for every pid whose tty names a pane.
//
// Pure: both halves are passed in, so the join is testable without a terminal.
// The tty comparison strips `/dev/` on both sides because `ps` and wezterm name
// the same device differently.
func JoinPanes(panes map[string]string, ttys map[int]string) map[int]string {
	byTTY := make(map[string]string, len(panes))
	for paneID, tty := range panes {
		name := strings.TrimPrefix(tty, "/dev/")
		if name == "" {
			continue
		}
		if _, ok := byTTY[name]; !ok {
			byTTY[name] = paneID
		}
	}
	joined := make(map[int]string, len(ttys))
	for pid, tty := range ttys {
		name := strings.TrimPrefix(tty, "/dev/")
		if paneID, ok := byTTY[name]; ok {
			joined[pid] = paneID
		}
	}
	return joined
}

// JoinDtachPanes returns {pid: pane id} for every dtach-wrapped pid whose dtach
// socket has an attach client on a live pane's tty.
//
// Pure: panes and the `ps` snapshot are passed in, so the join is testable
// without a terminal. `panes` is {pane id: tty_name}; `pids` are the session
// registry pids. A detached dtach session (live socket, no attach client) has
// no pane and is absent from the result — never mapped to a wrong one.
func JoinDtachPanes(
	panes map[string]string,
	snap DtachSnapshot,
	pids []int,
) map[int]string {
	paneByTTY := make(map[string]string, len(panes))
	for paneID, tty := range panes {
		name := strings.TrimPrefix(tty, "/dev/")
		if name == "" {
			continue
		}
		if _, ok := paneByTTY[name]; !ok {
			paneByTTY[name] = paneID
		}
	}
	socketByTTY := make(map[string]string)
	for _, proc := range snap {
		if proc.TTY == "" || proc.TTY == "??" {
			continue
		}
		if socket := ParseDtachSocket(proc.Args); socket != "" {
			socketByTTY[proc.TTY] = socket
		}
	}
	joined := make(map[int]string)
	for _, pid := range pids {
		socket := snap.SocketForPID(pid)
		if socket == "" {
			continue
		}
		for tty, clientSocket := range socketByTTY {
			if clientSocket != socket {
				continue
			}
			if paneID, ok := paneByTTY[tty]; ok {
				joined[pid] = paneID
			}
		}
	}
	return joined
}
