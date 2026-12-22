// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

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
	return &weztermPaneJoiner{now: time.Now, readSnapshot: ReadDtachSnapshot}
}

// dtachSnapshotTTL bounds how long one `ps` snapshot and one pane-list read are
// reused across pane lookups. The board resolves one session's pane per request,
// and each call spawned `ps -axww` and parsed the whole process table (measured
// 2026-12-21 on v0.571.3: ReadDtachSnapshot 1.08 s of a 240 s profile). A
// one-second window collapsed a burst but missed every request spaced more than
// a second apart: measured 2026-12-22 on the v0.583.3 240 s profile
// (`/tmp/cw-cpu-post-240s-v8-try1.pb.gz`), `handlePane` 1.18 s (4.84 %) —
// `ReadDtachSnapshot` 0.88 s (`os/exec.(*Cmd).Output` 0.48 s + `ParseDtachProcs`
// 0.39 s) and `paneclient.(*Client).List` 0.16 s. Five seconds keeps the join
// fresh for a jump (a session's pane does not move once attached) while
// collapsing lookups that arrive seconds apart.
const dtachSnapshotTTL = 5 * time.Second

type weztermPaneJoiner struct {
	// now, readSnapshot and listPanes are the seams a test counts through; nil
	// means time.Now, ReadDtachSnapshot and the pane client's List.
	now          func() time.Time
	readSnapshot func(ctx context.Context) (DtachSnapshot, error)
	listPanes    func(ctx context.Context) ([]paneclient.Pane, error)

	mu       sync.Mutex
	snapshot DtachSnapshot
	loaded   bool
	at       time.Time

	paneMap     map[string]string
	panesLoaded bool
	panesAt     time.Time
}

// dtachSnapshot returns the process-table snapshot, reusing one taken less than
// dtachSnapshotTTL ago. A failed read is never cached.
func (j *weztermPaneJoiner) dtachSnapshot(ctx context.Context) (DtachSnapshot, error) {
	now := j.now
	if now == nil {
		now = time.Now
	}
	j.mu.Lock()
	if j.loaded && now().Sub(j.at) < dtachSnapshotTTL {
		snapshot := j.snapshot
		j.mu.Unlock()
		return snapshot, nil
	}
	j.mu.Unlock()
	read := j.readSnapshot
	if read == nil {
		read = ReadDtachSnapshot
	}
	snapshot, err := read(ctx)
	if err != nil {
		return nil, err
	}
	j.mu.Lock()
	j.snapshot = snapshot
	j.at = now()
	j.loaded = true
	j.mu.Unlock()
	return snapshot, nil
}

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
	// One `ps` snapshot feeds both joins: the tty column of the requested pids
	// comes from the same read the dtach join walks, so a lookup no longer spawns
	// a second `ps` just for the tty column.
	snap, err := j.dtachSnapshot(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read process table for dtach sessions failed")
	}
	joined := JoinPanes(panes, snapshotTTYs(snap, pids))
	for pid, paneID := range JoinDtachPanes(panes, snap, pids) {
		if _, ok := joined[pid]; !ok {
			joined[pid] = paneID
		}
	}
	return joined, nil
}

// panes returns {pane id: tty name} from the claude-wrapper pane list route,
// reusing one read taken less than dtachSnapshotTTL ago. A failed read is never
// cached. The returned map is shared and must be treated as read-only.
func (j *weztermPaneJoiner) panes(ctx context.Context) (map[string]string, error) {
	now := j.now
	if now == nil {
		now = time.Now
	}
	j.mu.Lock()
	if j.panesLoaded && now().Sub(j.panesAt) < dtachSnapshotTTL {
		panes := j.paneMap
		j.mu.Unlock()
		return panes, nil
	}
	j.mu.Unlock()
	list := j.listPanes
	if list == nil {
		list = func(ctx context.Context) ([]paneclient.Pane, error) {
			return paneclient.FromEnv().List(ctx)
		}
	}
	rows, err := list(ctx)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "pane list read failed")
	}
	panes := paneRecordsToMap(rows)
	j.mu.Lock()
	j.paneMap = panes
	j.panesAt = now()
	j.panesLoaded = true
	j.mu.Unlock()
	return panes, nil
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

// snapshotTTYs returns {pid: tty} for the requested pids out of one process-table
// snapshot, with the `/dev/` prefix removed so the two halves compare on the same
// string. A requested pid absent from the snapshot has no tty entry.
func snapshotTTYs(snap DtachSnapshot, pids []int) map[int]string {
	ttys := make(map[int]string, len(pids))
	if len(pids) == 0 {
		return ttys
	}
	wanted := make(map[int]bool, len(pids))
	for _, pid := range pids {
		wanted[pid] = true
	}
	for _, proc := range snap {
		if !wanted[proc.PID] {
			continue
		}
		ttys[proc.PID] = strings.TrimPrefix(proc.TTY, "/dev/")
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

// DtachHolder is the optional half of a PaneJoiner that also knows which
// sessions dtach holds.
type DtachHolder interface {
	// DtachHeldPIDs returns the subset of pids whose own session dtach holds.
	DtachHeldPIDs(ctx context.Context, pids []int) (map[int]bool, error)
}

// DtachHeldPIDs answers from the same cached process table the pane join reads.
func (j *weztermPaneJoiner) DtachHeldPIDs(
	ctx context.Context,
	pids []int,
) (map[int]bool, error) {
	snapshot, err := j.dtachSnapshot(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read process table for dtach sessions failed")
	}
	running := snapshot.byPID()
	held := make(map[int]bool, len(pids))
	for _, pid := range pids {
		// The same two checks an attach and a detach make, so a board never offers
		// what they would refuse.
		if running[pid].isClaude() && holdingSocket(running, pid) != "" {
			held[pid] = true
		}
	}
	return held, nil
}

// dtachHeld reads which pids dtach holds, or nothing when the joiner cannot say:
// a caller then offers no detach, which is the safe side.
func dtachHeld(ctx context.Context, joiner PaneJoiner, pids []int) map[int]bool {
	holder, ok := joiner.(DtachHolder)
	if !ok {
		return nil
	}
	held, err := holder.DtachHeldPIDs(ctx, pids)
	if err != nil {
		return nil
	}
	return held
}
