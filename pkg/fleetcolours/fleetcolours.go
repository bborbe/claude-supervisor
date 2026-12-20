// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package fleetcolours is the session-colour census: what each live session is
// coloured.
//
// Ported from the Python `fleet-colours` script. Colour is the operator's attention-cost
// ranking, and it is persisted in exactly one place: the session transcript. Every
// turn re-emits `{"type":"agent-color","agentColor":"<colour>"}` carrying the
// CURRENT colour, so the LAST such record in a transcript is the live value.
// Neither the pane list nor `~/.claude/sessions/*.json` carries a colour key,
// which is why the census reads transcripts.
//
// The census joins the session registry (`~/.claude/sessions/*.json`) to
// transcripts (`~/.claude/projects/*/<session-id>.jsonl`) on sessionId.
//
// The backlog measure is green+blue+cyan: sessions that cost a keystroke per step
// and are not yet converted to something autonomous. `default` is reported
// separately rather than folded in, because a session whose transcript carries no
// `agent-color` record has UNKNOWN colour, not a known-neutral one. `purple` is a
// lifecycle overlay (finished), not a role, and is likewise reported apart.
//
// Claude panes are identified by joining the pane list tty_name against the
// tty of a live `claude` process in `ps`, keyed on the registry's pid. Panes are
// NOT matched on their title glyph (an animation frame that changes with session
// state) nor on cwd (every vault session shares one, so cwd collides).
//
// The census is ALWAYS every live session — there is no project scope to get
// wrong, so a count can never silently undercount the fleet.
//
// ⚠️ Panes are read through PaneTitles, which reports `false` when the query
// failed and an empty map only when WezTerm genuinely answered with no panes.
// Those are different answers — a failed read cannot prove any session is
// headless — so every document carries PanesRead, and a row's Pane is nil rather
// than empty when it is false. A zero there is exactly what a broken transport
// used to report as a measurement.
package fleetcolours

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/paneclient"
)

// Backlog colours are the ones that cost a keystroke per step.
var Backlog = []string{"green", "blue", "cyan"}

const (
	// Default is the colour of a transcript that exists but carries no agent-color
	// record: colour never set.
	Default = "default"
	// Unknown is the colour of a session with no transcript on disk: nothing to
	// read. Different states — collapsing them would report a guess as a
	// measurement.
	Unknown = "unknown"
)

// probeTimeout bounds each external query (`ps`, the pane list route). The Python
// used 10 s; a wedged wezterm is otherwise an unbounded render.
const probeTimeout = 10 * time.Second

// Row is one live session's census line.
type Row struct {
	// SessionID is the registry's sessionId.
	SessionID string `json:"session_id"`
	// Colour is the transcript's last agent-color record, or Default when the
	// transcript carries none, or Unknown when there is no transcript.
	Colour string `json:"colour"`
	// Name is the registry's name for the session.
	Name string `json:"name"`
	// Project is the last two path segments of the session's cwd.
	Project string `json:"project"`
	// Transcript is the transcript path, or "" when there is none. It is the
	// provenance of every colour printed, so a reader can re-read the same file.
	Transcript string `json:"transcript"`
	// Pane is the wezterm pane id, or nil when the pane is UNKNOWN — not when the
	// session is known to be headless. It is an int like the Python's `pane_id`.
	Pane *int `json:"pane"`
}

// Census is the census's whole answer.
type Census struct {
	// Rows is one row per live session, in registry order.
	Rows []Row
	// PanesRead is false when either half of the pid → tty → pane chain failed.
	// A consumer that reads a pane count must read this first, or a broken
	// transport reads as a measured zero.
	PanesRead bool
}

// Config are the census's inputs. Every field is optional; a zero value reads the
// operator's own machine, which is what the command does.
type Config struct {
	// SessionsDir is the session registry directory; default `~/.claude/sessions`.
	SessionsDir string
	// ProjectsDir is the transcript root; default `~/.claude/projects`.
	ProjectsDir string
	// PIDTTYs overrides the `ps` probe, for tests.
	PIDTTYs func(ctx context.Context) (map[int]string, bool)
	// PaneTitles overrides the pane list route probe, for tests.
	PaneTitles func(ctx context.Context) (map[string]int, bool)
	// Dtach overrides the dtach probe, for tests. It returns {claude pid: dtach
	// socket} and {dtach socket: pane tty name}, and whether the read ran.
	Dtach func(ctx context.Context) (map[int]string, map[string]string, bool)
}

// Counts returns the colour histogram over rows.
func Counts(rows []Row) map[string]int {
	counts := make(map[string]int, len(rows))
	for _, row := range rows {
		counts[row.Colour]++
	}
	return counts
}

// BacklogCount is the number of rows coloured green, blue or cyan.
func BacklogCount(counts map[string]int) int {
	total := 0
	for _, colour := range Backlog {
		total += counts[colour]
	}
	return total
}

// PanedCount is the number of rows whose pane is known. It is only meaningful when
// Census.PanesRead is true.
func PanedCount(rows []Row) int {
	total := 0
	for _, row := range rows {
		if row.Pane != nil {
			total++
		}
	}
	return total
}

// Read runs the census. A non-empty sessionPrefix narrows it to the sessions whose
// id starts with that prefix, exactly as the Python `--session` flag did.
func Read(ctx context.Context, cfg Config, sessionPrefix string) Census {
	ttys, ttysOK := probePIDTTYs(ctx, cfg)
	panes, panesOK := probePaneTitles(ctx, cfg)
	dtachSocketByPID, dtachTTYBySocket, dtachOK := probeDtach(ctx, cfg)
	// Both halves of pid → tty → pane must have been read. A failed `ps` leaves the
	// tty map unknown, which makes every row's pane unknown too — so the pane count
	// is not a measurement, and reporting one would be the same false zero the pane
	// half was fixed for. The dtach probe is part of the same `ps` read: a failed
	// dtach read would leave every dtach-wrapped session looking headless.
	census := Census{PanesRead: panesOK && ttysOK && dtachOK}
	for _, rec := range readRegistry(cfg.SessionsDir) {
		if sessionPrefix != "" && !strings.HasPrefix(rec.SessionID, sessionPrefix) {
			continue
		}
		transcript := findTranscript(cfg.ProjectsDir, rec.SessionID)
		colour := Unknown
		if transcript != "" {
			colour = Default
			if last, ok := LastColour(transcript); ok {
				colour = last
			}
		}
		row := Row{
			SessionID:  rec.SessionID,
			Colour:     colour,
			Name:       rec.Name,
			Project:    ProjectLabel(rec.CWD),
			Transcript: transcript,
		}
		// pid → tty → pane. The registry carries the pid; wezterm exposes the tty.
		if ttysOK && rec.PID != nil {
			if tty, ok := ttys[*rec.PID]; ok {
				if pane, ok := panes[tty]; ok {
					row.Pane = &pane
				}
			}
		}
		// dtach fallback: a dtach-wrapped claude's tty is the dtach server's pty,
		// not the pane tty, so the tty join misses it. The socket is the join key —
		// claude pid → parent dtach server argv → socket; socket → the pane whose
		// tty hosts the dtach attach client.
		if row.Pane == nil && rec.PID != nil {
			if socket, ok := dtachSocketByPID[*rec.PID]; ok {
				if tty, ok := dtachTTYBySocket[socket]; ok {
					if pane, ok := panes[tty]; ok {
						row.Pane = &pane
					}
				}
			}
		}
		census.Rows = append(census.Rows, row)
	}
	return census
}

// registryRecord is one entry of the session registry, reduced to what the census
// reads.
type registryRecord struct {
	SessionID string
	Name      string
	CWD       string
	PID       *int
}

// readRegistry reads every usable entry of the session registry, sorted by path so
// the row order is stable across runs.
func readRegistry(dir string) []registryRecord {
	dir = orDefault(dir, defaultSessionsDir())
	if !isDir(dir) {
		return nil
	}
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil
	}
	sort.Strings(paths)
	out := make([]registryRecord, 0, len(paths))
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal(data, &rec); err != nil {
			continue
		}
		sid, _ := rec["sessionId"].(string)
		if sid == "" {
			continue
		}
		out = append(out, registryRecord{
			SessionID: sid,
			Name:      asString(rec["name"]),
			CWD:       asString(rec["cwd"]),
			PID:       asInt(rec["pid"]),
		})
	}
	return out
}

// findTranscript returns the session's transcript path, or "" when it has none.
func findTranscript(projectsDir, sid string) string {
	dir := orDefault(projectsDir, defaultProjectsDir())
	hits, err := filepath.Glob(filepath.Join(dir, "*", sid+".jsonl"))
	if err != nil || len(hits) == 0 {
		return ""
	}
	return hits[0]
}

// colourMarker is the quoted type VALUE, not `"type":"agent-color"` — the latter
// assumes compact separators, so a serialization change upstream would silently
// report every session as `default`.
var colourMarker = []byte(`"agent-color"`)

// colourChunk is how far back one read reaches. Measured 2026-12-07: the forward
// line loop over 45 live transcripts cost 3.2 s of a fleet-board render; scanning
// backwards from the tail reads only what it needs.
const colourChunk = 64 * 1024

// lastColour returns the last agent-color record's colour in the transcript.
//
// It scans BACKWARDS for the marker and stops at the first line that parses with a
// colour: that is exactly the line a forward pass would have kept last (`… or
// colour` keeps the newest truthy value).
//
// The second return is false when the transcript carries no usable record — either
// it is empty, unreadable, or every record has an empty colour. That is "colour
// never set", never an error.
func LastColour(path string) (string, bool) {
	file, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return "", false
	}
	size := info.Size()
	if size == 0 {
		return "", false
	}
	// ⚠️ **Each chunk is scanned ONCE; only the one partial line at its head is carried
	// into the next read.** The obvious form — prepend every chunk to a growing window and
	// rescan it — re-copies and re-scans the whole accumulated tail on every iteration,
	// which is quadratic in the file size. Measured 2026-12-14 on the live fleet: 72
	// sessions took **85 s** that way, and the same census takes ~1 s with the carry.
	var carry []byte
	end := size
	for end > 0 {
		start := end - colourChunk
		if start < 0 {
			start = 0
		}
		chunk := make([]byte, end-start)
		if _, err := file.ReadAt(chunk, start); err != nil && !errors.Is(err, io.EOF) {
			return "", false
		}
		window := chunk
		if len(carry) > 0 {
			// The carried TAIL of a line whose head is in this chunk and whose rest
			// continues into the one after it.
			window = append(append(make([]byte, 0, len(chunk)+len(carry)), chunk...), carry...)
		}
		if colour, found, needMore := scanBackwards(window, start > 0); found {
			return colour, true
		} else if needMore {
			// The window's first line starts before this chunk — a line longer than
			// colourChunk. Keep the whole window so the next earlier chunk completes it.
			carry = append(carry[:0], window...)
			end = start
			continue
		}
		// ⚠️ Carry the chunk's LEADING partial line unconditionally, never only when the
		// scan asked for it. A record straddling the boundary whose marker falls in the
		// EARLIER chunk carries no marker in this one, so `scanBackwards` cannot report it
		// as incomplete — and a `needMore`-gated carry silently drops that record, which is
		// a stale colour or `default`, never an error.
		if start > 0 {
			if at := indexByte(chunk, '\n'); at >= 0 {
				carry = append(carry[:0], chunk[:at]...)
			} else {
				// No newline in this chunk: the line continues across it into the
				// carried tail from the later chunks, so keep both (chunk precedes carry).
				combined := make([]byte, 0, len(chunk)+len(carry))
				combined = append(combined, chunk...)
				combined = append(combined, carry...)
				carry = combined
			}
		}
		end = start
	}
	return "", false
}

// scanBackwards looks for the newest agent-color line wholly contained in window.
//
// headIncomplete says window starts mid-file, so a line beginning at offset 0 is
// truncated and must not be parsed — needMore asks the caller for a larger window
// instead.
func scanBackwards(window []byte, headIncomplete bool) (colour string, found, needMore bool) {
	end := len(window)
	for end > 0 {
		at := lastIndex(window[:end], colourMarker)
		if at < 0 {
			return "", false, false
		}
		start := lastIndexByte(window[:at], '\n') + 1
		stop := at + indexByte(window[at:], '\n')
		if stop < at {
			stop = len(window)
		}
		if headIncomplete && start == 0 {
			return "", false, true
		}
		var record struct {
			AgentColor string `json:"agentColor"`
		}
		if err := json.Unmarshal(window[start:stop], &record); err == nil && record.AgentColor != "" {
			return record.AgentColor, true, false
		}
		end = start
	}
	return "", false, false
}

// probePIDTTYs returns pid → tty for every live `claude` process, and whether the
// query could be run at all.
//
// ⚠️ false, never an empty map, for a failed query: a failed `ps` cannot prove a
// session has no tty any more than it can prove one has, so no caller may read it
// as "nothing is attached". An empty map is reserved for a `ps` that answered with
// no matching process — a real empty answer.
func probePIDTTYs(ctx context.Context, cfg Config) (map[int]string, bool) {
	if cfg.PIDTTYs != nil {
		return cfg.PIDTTYs(ctx)
	}
	timeoutCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	out, err := exec.CommandContext(timeoutCtx, "ps", "-eo", "pid=,tty=,comm=").Output()
	if err != nil {
		return nil, false
	}
	return parsePSTtys(out), true
}

// parsePSTtys reduces `ps -eo pid=,tty=,comm=` output to pid → tty.
//
// ⚠️ **A `??` tty is DROPPED, not carried as a path** — `??` is ps's "no controlling
// terminal", and a `/dev/??` entry would make a headless process look attached to a
// pane that does not exist. **`comm` is matched on the REMAINDER of the line**, because
// a path with spaces would otherwise shift the columns.
func parsePSTtys(out []byte) map[int]string {
	ttys := map[int]string{}
	for _, line := range strings.Split(string(out), "\n") {
		parts := strings.Fields(line)
		if len(parts) < 3 {
			continue
		}
		if strings.TrimSpace(strings.Join(parts[2:], " ")) != "claude" {
			continue
		}
		pid, err := strconv.Atoi(parts[0])
		if err != nil {
			continue
		}
		tty := strings.TrimSpace(parts[1])
		if tty == "" || tty == "??" {
			continue
		}
		if !strings.HasPrefix(tty, "/dev/") {
			tty = "/dev/" + tty
		}
		ttys[pid] = tty
	}
	return ttys
}

// probeDtach returns the dtach half of the join: {claude pid: dtach socket} and
// {dtach socket: pane tty name}, and whether the read ran.
//
// ⚠️ false, never an empty pair, for a failed query: a failed `ps` cannot prove a
// session is not dtach-wrapped any more than it can prove it is, so no caller may
// read it as "no dtach sessions". An empty pair is reserved for a `ps` that
// answered with no dtach process — a real empty answer.
func probeDtach(
	ctx context.Context,
	cfg Config,
) (map[int]string, map[string]string, bool) {
	if cfg.Dtach != nil {
		return cfg.Dtach(ctx)
	}
	timeoutCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	snap, err := pkg.ReadDtachSnapshot(timeoutCtx)
	if err != nil {
		return nil, nil, false
	}
	ttyBySocket := map[string]string{}
	for _, proc := range snap {
		socket := pkg.ParseDtachSocket(proc.Args)
		if socket == "" || proc.TTY == "" || proc.TTY == "??" {
			continue
		}
		if _, ok := ttyBySocket[socket]; !ok {
			ttyBySocket[socket] = "/dev/" + proc.TTY
		}
	}
	socketByPID := map[int]string{}
	for _, proc := range snap {
		if socket := snap.SocketForPID(proc.PID); socket != "" {
			socketByPID[proc.PID] = socket
		}
	}
	return socketByPID, ttyBySocket, true
}

// probePaneTitles returns tty_name → pane id for every pane the wrapper reports, and
// whether the query could be run at all.
//
// ⚠️ false, never an empty map, for a failed query: a failed pane list read
// cannot prove a session is in no pane any more than it can prove one is, so no
// caller may read it as "the fleet is headless". An empty map is reserved for a
// wrapper that answered with zero panes — a real empty answer that must keep
// working.
func probePaneTitles(ctx context.Context, cfg Config) (map[string]int, bool) {
	if cfg.PaneTitles != nil {
		return cfg.PaneTitles(ctx)
	}
	timeoutCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	panes, err := paneclient.FromEnv().List(timeoutCtx)
	if err != nil {
		return nil, false
	}
	byTTY := make(map[string]int, len(panes))
	for _, pane := range panes {
		if pane.TTYName == "" {
			continue
		}
		byTTY[pane.TTYName] = pane.PaneID
	}
	return byTTY, true
}

// projectLabel is the last two path segments of cwd, or "—" when there is none.
func ProjectLabel(cwd string) string {
	if cwd == "" {
		return "—"
	}
	parts := make([]string, 0, 4)
	for _, part := range strings.Split(filepath.ToSlash(cwd), "/") {
		if part == "" || part == "Users" {
			continue
		}
		parts = append(parts, part)
	}
	if len(parts) >= 2 {
		return parts[len(parts)-2] + "/" + parts[len(parts)-1]
	}
	if len(parts) == 1 {
		return parts[0]
	}
	return "—"
}

// defaultSessionsDir is the registry Claude Code maintains.
func defaultSessionsDir() string {
	return expandHome("~/.claude/sessions")
}

// defaultProjectsDir is the transcript root.
func defaultProjectsDir() string {
	return expandHome("~/.claude/projects")
}

// orDefault returns value, or fallback when value is empty.
func orDefault(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

// expandHome replaces a leading ~ with the user's home directory.
func expandHome(path string) string {
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

// isDir reports whether path is an existing directory.
func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// asString returns v as a string, or "" when it is not one.
func asString(value any) string {
	if s, ok := value.(string); ok {
		return s
	}
	return ""
}

// asInt returns v as an int, or nil when it is not a JSON number.
func asInt(value any) *int {
	switch typed := value.(type) {
	case float64:
		n := int(typed)
		return &n
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return nil
		}
		n := int(parsed)
		return &n
	}
	return nil
}

// lastIndex is the index of the last occurrence of needle, or -1.
func lastIndex(haystack, needle []byte) int {
	return bytes.LastIndex(haystack, needle)
}

// lastIndexByte is the index of the last byte c, or -1.
func lastIndexByte(haystack []byte, c byte) int {
	return bytes.LastIndexByte(haystack, c)
}

// indexByte is the index of the first byte c, or -1.
func indexByte(haystack []byte, c byte) int {
	return bytes.IndexByte(haystack, c)
}

// PIDTTYsOf is pid → tty for every live `claude` process, and whether the query could be
// run at all.
//
// ⚠️ **Exported so a subprocess consumer can reach it.** `who-needs-me.py` needs exactly
// this map and cannot import Go; without a surface it would keep its own `ps` parser, which
// is the second-implementation drift this package exists to remove.
//
// ⚠️ **false, never an empty map, for a failed query** — a failed `ps` cannot prove a
// session has no tty any more than it can prove one has.
func PIDTTYsOf(ctx context.Context, cfg Config) (map[int]string, bool) {
	return probePIDTTYs(ctx, cfg)
}
