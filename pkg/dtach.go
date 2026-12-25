// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/bborbe/errors"
)

// Dtach is the supervisor's view of the dtach sessions the cc-* launchers run.
//
// Since 2026-12-19 every interactive cc-* launcher execs
// `dtach -A /tmp/cc-detach-<uid>/cc-<pid>.sock -r winch -z env CC_DETACHED=1 "$0" "$@"`
// (the `cc-env.sh` `CC_DETACH` gate). The dtach server holds the session's pty
// and the claude process is its child, while the WezTerm pane (when a tab is
// attached) runs the `dtach -A <socket>` attach client on the pane's tty. So
// claude's own tty is the pty the dtach server allocated, NOT the pane tty, and
// the old pid → tty → pane join no longer matches a dtach-wrapped session.
//
// The socket is the value both sides carry:
//
//   - claude pid → its parent (the dtach server) argv → socket;
//   - pane tty → the `dtach -A <socket>` client process on that tty → socket.
//
// Every read here returns an error (never an empty answer) when `ps` fails:
// "no dtach session" and "could not ask" are different facts, and collapsing
// them would report a broken read as a fleet with nothing attached.

const (
	// dtachProbeTimeout bounds one `ps` snapshot.
	dtachProbeTimeout = 10 * time.Second
	// dtachSendTimeout bounds one `dtach -p` write.
	dtachSendTimeout = 15 * time.Second
	// dtachKillTimeout bounds the wait for the socket to disappear after the
	// session's claude process was signalled.
	dtachKillTimeout = 10 * time.Second
	// dtachKillPoll is how often the socket is re-checked while waiting.
	dtachKillPoll = 50 * time.Millisecond
	// dtachAncestorHops is how far the parent walk looks for a `dtach` argv. The
	// live tree is claude → dtach server (one hop); the extra hops cover an
	// intermediate `env` or shell wrapper.
	dtachAncestorHops = 3
	// dtachTranscriptTailBytes bounds the transcript read — the same 256 KiB tail
	// window the roster reads.
	dtachTranscriptTailBytes = 256 * 1024
	// dtachTranscriptMaxChars caps the text DtachTranscriptText returns.
	dtachTranscriptMaxChars = 16 * 1024
)

// dtachBinaryCandidates are where the dtach binary is looked for, in order —
// PATH first, then the Homebrew prefixes, because the launchd job's PATH is not
// an interactive shell's.
var dtachBinaryCandidates = []string{
	"dtach",
	"/opt/homebrew/bin/dtach",
	"/usr/local/bin/dtach",
}

// DtachProc is one process from a `ps` snapshot, reduced to the fields the
// dtach join reads.
type DtachProc struct {
	PID  int
	PPID int
	TTY  string // bare name, e.g. "ttys036"; "??" when there is no controlling terminal
	Args string
}

// DtachSnapshot is one `ps` read: every process the dtach join reads.
type DtachSnapshot []DtachProc

// ParseDtachSocket returns the socket path from a `dtach` argv, "" otherwise.
//
// Both the attach client and the dtach server carry the same argv shape
// (`dtach -A <socket> ...`), so one parser covers both. The socket is the
// argument after the mode flag.
func ParseDtachSocket(args string) string {
	fields := strings.Fields(args)
	if len(fields) < 3 {
		return ""
	}
	if filepath.Base(fields[0]) != "dtach" {
		return ""
	}
	for i := 1; i < len(fields)-1; i++ {
		switch fields[i] {
		case "-A", "-a", "-c", "-n", "-N":
			return fields[i+1]
		}
	}
	return ""
}

// ParseDtachProcs reads `ps -axww -o pid=,ppid=,tty=,args=` output. The args
// column is last because it contains spaces.
func ParseDtachProcs(output string) DtachSnapshot {
	procs := DtachSnapshot{}
	for line := range strings.SplitSeq(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil {
			continue
		}
		ppid, err := strconv.Atoi(fields[1])
		if err != nil {
			continue
		}
		procs = append(procs, DtachProc{
			PID:  pid,
			PPID: ppid,
			TTY:  fields[2],
			Args: strings.Join(fields[3:], " "),
		})
	}
	return procs
}

// ReadDtachSnapshot runs one `ps` and returns the snapshot. An error means the
// read failed — never an empty snapshot.
func ReadDtachSnapshot(ctx context.Context) (DtachSnapshot, error) {
	runCtx, cancel := context.WithTimeout(ctx, dtachProbeTimeout)
	defer cancel()
	// #nosec G204 -- argv is a compile-time literal.
	out, err := exec.CommandContext(
		runCtx, "ps", "-axww", "-o", "pid=,ppid=,tty=,args=",
	).Output()
	if err != nil {
		return nil, errors.Wrap(ctx, err, "ps failed")
	}
	return ParseDtachProcs(string(out)), nil
}

// byPID indexes the snapshot by pid.
func (s DtachSnapshot) byPID() map[int]DtachProc {
	byPID := make(map[int]DtachProc, len(s))
	for _, proc := range s {
		byPID[proc.PID] = proc
	}
	return byPID
}

// SocketForPID returns the dtach socket hosting pid: pid's parent (the dtach
// server) carries `dtach -A <socket>` in its argv. "" when pid is not
// dtach-wrapped.
func (s DtachSnapshot) SocketForPID(pid int) string {
	byPID := s.byPID()
	cur := pid
	for range dtachAncestorHops {
		proc, ok := byPID[cur]
		if !ok || proc.PPID <= 1 {
			return ""
		}
		parent, ok := byPID[proc.PPID]
		if !ok {
			return ""
		}
		if socket := ParseDtachSocket(parent.Args); socket != "" {
			return socket
		}
		cur = parent.PID
	}
	return ""
}

// SocketForTTY returns the dtach socket of the attach client whose controlling
// terminal is tty (e.g. "/dev/ttys036" or "ttys036"). "" when no dtach client
// runs on that tty.
func (s DtachSnapshot) SocketForTTY(tty string) string {
	bare := strings.TrimPrefix(tty, "/dev/")
	if bare == "" || bare == "??" {
		return ""
	}
	for _, proc := range s {
		if proc.TTY != bare {
			continue
		}
		if socket := ParseDtachSocket(proc.Args); socket != "" {
			return socket
		}
	}
	return ""
}

// ClientTTYForSocket returns the pane tty the socket's attach client holds
// (with the `/dev/` prefix), "" when the session is detached (no client
// attached).
func (s DtachSnapshot) ClientTTYForSocket(socket string) string {
	for _, proc := range s {
		if proc.TTY == "" || proc.TTY == "??" {
			continue
		}
		if ParseDtachSocket(proc.Args) == socket {
			return "/dev/" + proc.TTY
		}
	}
	return ""
}

// isClaude reports whether the process is a Claude Code CLI.
func (p DtachProc) isClaude() bool {
	words := strings.Fields(p.Args)
	return len(words) > 0 && filepath.Base(words[0]) == "claude"
}

// holdingSocket returns the dtach socket that holds pid's own session, "" when
// none does.
//
// ⚠️ Stricter than SocketForPID, which answers for anything below a dtach server.
// A claude started from another session's shell sits below that session's dtach
// too, and must not be taken for it: the walk stops at the first claude above.
func holdingSocket(byPID map[int]DtachProc, pid int) string {
	cur := byPID[pid]
	for range dtachAncestorHops {
		parent, ok := byPID[cur.PPID]
		if !ok || cur.PPID <= 1 || parent.isClaude() {
			return ""
		}
		if socket := ParseDtachSocket(parent.Args); socket != "" {
			return socket
		}
		cur = parent
	}
	return ""
}

// OwnSocketForPID returns the dtach socket that holds pid's own session, "" when
// none does. Unlike SocketForPID it never answers with the socket of a session pid
// was merely started from, so it is the one to use before ending anything.
func (s DtachSnapshot) OwnSocketForPID(pid int) string {
	return holdingSocket(s.byPID(), pid)
}

// ClientTTYs returns the tty (with the `/dev/` prefix) of every client attached to
// socket, empty when the session is detached.
func (s DtachSnapshot) ClientTTYs(socket string) []string {
	bare := s.clientTTYs(socket)
	ttys := make([]string, 0, len(bare))
	for _, tty := range bare {
		ttys = append(ttys, "/dev/"+tty)
	}
	return ttys
}

// clientTTYs returns the bare tty of every client attached to socket. dtach
// mirrors clients, so one session can show in several terminals at once.
func (s DtachSnapshot) clientTTYs(socket string) []string {
	var ttys []string
	for _, proc := range s {
		if proc.TTY == "" || proc.TTY == "??" {
			continue
		}
		if ParseDtachSocket(proc.Args) == socket {
			ttys = append(ttys, strings.TrimPrefix(proc.TTY, "/dev/"))
		}
	}
	return ttys
}

// DtachSessionMaps is the dtach join precomputed for every pid, tty and socket in one
// snapshot — the JSON shape `claude-wrapper dtach-sessions` prints for its callers.
//
// The Python callers (`jump.py`, `who-needs-me.py`) resolve their joins with plain
// map lookups on this object instead of loading a Python module.
type DtachSessionMaps struct {
	// TTYByPID is {pid: bare tty} for every process with a controlling terminal.
	TTYByPID map[string]string `json:"tty_by_pid"`
	// SocketForPID is {pid: dtach socket} for every dtach-wrapped process.
	SocketForPID map[string]string `json:"socket_for_pid"`
	// SocketForTTY is {bare tty: dtach socket} for every tty carrying an attach client.
	SocketForTTY map[string]string `json:"socket_for_tty"`
	// ClientTTYForSocket is {socket: pane tty with /dev/} for every attached socket.
	ClientTTYForSocket map[string]string `json:"client_tty_for_socket"`
}

// SessionMaps precomputes the dtach join for every entry in the snapshot.
func (s DtachSnapshot) SessionMaps() DtachSessionMaps {
	maps := DtachSessionMaps{
		TTYByPID:           map[string]string{},
		SocketForPID:       map[string]string{},
		SocketForTTY:       map[string]string{},
		ClientTTYForSocket: map[string]string{},
	}
	for _, proc := range s {
		pid := strconv.Itoa(proc.PID)
		if proc.TTY != "" && proc.TTY != "??" {
			maps.TTYByPID[pid] = proc.TTY
		}
		if socket := s.SocketForPID(proc.PID); socket != "" {
			maps.SocketForPID[pid] = socket
		}
		if proc.TTY == "" || proc.TTY == "??" {
			continue
		}
		if _, seen := maps.SocketForTTY[proc.TTY]; !seen {
			if socket := s.SocketForTTY(proc.TTY); socket != "" {
				maps.SocketForTTY[proc.TTY] = socket
			}
		}
		if socket := ParseDtachSocket(proc.Args); socket != "" {
			if _, seen := maps.ClientTTYForSocket[socket]; !seen {
				maps.ClientTTYForSocket[socket] = "/dev/" + proc.TTY
			}
		}
	}
	return maps
}

// ServerPIDForSocket returns the pid of the dtach server (the process with no
// controlling terminal carrying the socket argv), 0 when none is found.
func (s DtachSnapshot) ServerPIDForSocket(socket string) int {
	for _, proc := range s {
		if ParseDtachSocket(proc.Args) != socket {
			continue
		}
		if proc.TTY == "??" || proc.TTY == "" {
			return proc.PID
		}
	}
	// No server identified by tty — take the dtach process that has a non-dtach
	// child.
	for _, proc := range s {
		if ParseDtachSocket(proc.Args) != socket {
			continue
		}
		for _, child := range s {
			if child.PPID == proc.PID && ParseDtachSocket(child.Args) == "" {
				return proc.PID
			}
		}
	}
	return 0
}

// ChildPIDsForSocket returns the processes running under the dtach server for
// socket — the claude process. Sorted so the answer is stable.
func (s DtachSnapshot) ChildPIDsForSocket(socket string) []int {
	servers := map[int]bool{}
	for _, proc := range s {
		if ParseDtachSocket(proc.Args) != socket {
			continue
		}
		if proc.TTY == "??" || proc.TTY == "" {
			servers[proc.PID] = true
		}
	}
	if len(servers) == 0 {
		if server := s.ServerPIDForSocket(socket); server != 0 {
			servers[server] = true
		}
	}
	var children []int
	for _, proc := range s {
		if !servers[proc.PPID] {
			continue
		}
		if ParseDtachSocket(proc.Args) != "" {
			continue
		}
		children = append(children, proc.PID)
	}
	sort.Ints(children)
	return children
}

// DtachSocketForPID resolves pid's dtach socket with one `ps` read. "" means
// the process is not dtach-wrapped; an error means `ps` could not be read.
func DtachSocketForPID(ctx context.Context, pid int) (string, error) {
	snap, err := ReadDtachSnapshot(ctx)
	if err != nil {
		return "", err
	}
	return snap.SocketForPID(pid), nil
}

// DtachSocketForTTY resolves the dtach socket whose attach client runs on tty.
// "" means no dtach client is on that tty; an error means `ps` could not be
// read.
func DtachSocketForTTY(ctx context.Context, tty string) (string, error) {
	snap, err := ReadDtachSnapshot(ctx)
	if err != nil {
		return "", err
	}
	return snap.SocketForTTY(tty), nil
}

// resolveDtachBinary returns the first dtach candidate that resolves to an
// executable.
func resolveDtachBinary() (string, error) {
	for _, candidate := range dtachBinaryCandidates {
		if path, err := exec.LookPath(candidate); err == nil {
			return path, nil
		}
	}
	return "", errors.New(context.Background(), "dtach not found on PATH or in the Homebrew prefixes")
}

// DtachSend copies text into the dtach session at socket (`dtach -p <socket>`).
// It reaches a detached session — there is no WezTerm pane to type into.
func DtachSend(ctx context.Context, socket, text string) error {
	binary, err := resolveDtachBinary()
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(ctx, dtachSendTimeout)
	defer cancel()
	// #nosec G204 -- binary is the resolved dtach; socket is a dtach socket path
	// read from the session's own argv, and text is passed on stdin.
	cmd := exec.CommandContext(runCtx, binary, "-p", socket)
	cmd.Stdin = strings.NewReader(text)
	cmd.WaitDelay = 500 * time.Millisecond
	if out, err := cmd.CombinedOutput(); err != nil {
		return errors.Wrapf(ctx, err, "dtach -p %s failed: %s", socket, strings.TrimSpace(string(out)))
	}
	return nil
}

// DtachKill closes the dtach session at socket: SIGTERM the claude process under
// the dtach server and wait for the socket to disappear (the server exits with
// its child and unlinks the socket). A socket that is still present after the
// deadline is an error — the caller must not report a close that did not happen.
func DtachKill(ctx context.Context, socket string) error {
	if socket == "" {
		return errors.New(ctx, "no dtach socket to close")
	}
	snap, err := ReadDtachSnapshot(ctx)
	if err != nil {
		return err
	}
	targets := snap.ChildPIDsForSocket(socket)
	if len(targets) == 0 {
		if server := snap.ServerPIDForSocket(socket); server != 0 {
			targets = []int{server}
		}
	}
	if len(targets) == 0 {
		return errors.Errorf(ctx, "no dtach server or child found for socket %s", socket)
	}
	for _, pid := range targets {
		if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
			return errors.Wrapf(ctx, err, "signal dtach session pid %d failed", pid)
		}
	}
	deadline := time.Now().Add(dtachKillTimeout)
	for {
		if _, statErr := os.Stat(socket); os.IsNotExist(statErr) {
			return nil
		}
		if !time.Now().Before(deadline) {
			return errors.Errorf(ctx, "dtach socket %s still present after signalling pid(s) %v", socket, targets)
		}
		select {
		case <-ctx.Done():
			return errors.Wrap(ctx, ctx.Err(), "waiting for dtach socket to disappear")
		case <-time.After(dtachKillPoll):
		}
	}
}

// DtachTranscriptText returns the recent conversation text of the dtach session
// at socket — the get-text answer for a session with no WezTerm pane.
//
// The session is resolved socket → dtach server's child (claude) pid → session
// registry entry → session id → transcript file; the text is the `text` blocks
// of the last user and assistant records, capped to dtachTranscriptMaxChars.
func DtachTranscriptText(ctx context.Context, socket string) (string, error) {
	if socket == "" {
		return "", errors.New(ctx, "no dtach socket to read")
	}
	snap, err := ReadDtachSnapshot(ctx)
	if err != nil {
		return "", err
	}
	children := snap.ChildPIDsForSocket(socket)
	if len(children) == 0 {
		return "", errors.Errorf(ctx, "no process under the dtach server for %s", socket)
	}
	entries, err := NewSessionRegistry("").Entries(ctx)
	if err != nil {
		return "", errors.Wrap(ctx, err, "read session registry failed")
	}
	sessionID := ""
	for _, entry := range entries {
		if slices.Contains(children, entry.PID) {
			sessionID = entry.SessionID
			break
		}
	}
	if sessionID == "" {
		return "", errors.Errorf(ctx, "no registry entry for dtach child pid(s) %v", children)
	}
	path := dtachTranscriptPath(sessionID)
	if path == "" {
		return "", errors.Errorf(ctx, "no transcript for session %s", sessionID)
	}
	return dtachReadTranscriptText(ctx, path)
}

// dtachTranscriptPath finds the transcript file for a session id.
//
// Served from the process-wide project transcript index (dtach_transcripts.go),
// rebuilt only when the projects root or a project directory mtime moves: a
// filepath.Glob here listed every project directory per request (4.17 s of the
// 6.40 s handler.Dtach in the v0.600.1 300 s profile).
func dtachTranscriptPath(sessionID string) string {
	return dtachTranscripts.path(sessionID)
}

// dtachReadTranscriptText renders the last text blocks of a transcript's tail.
func dtachReadTranscriptText(ctx context.Context, path string) (string, error) {
	file, err := os.Open(path) //nolint:gosec // G304: the path is the session's own transcript
	if err != nil {
		return "", errors.Wrapf(ctx, err, "open transcript %s failed", path)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return "", errors.Wrapf(ctx, err, "stat transcript %s failed", path)
	}
	offset := int64(0)
	if info.Size() > dtachTranscriptTailBytes {
		offset = info.Size() - dtachTranscriptTailBytes
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return "", errors.Wrapf(ctx, err, "seek transcript %s failed", path)
	}
	reader := bufio.NewReader(file)
	if offset > 0 {
		if _, err := reader.ReadString('\n'); err != nil && err != io.EOF {
			return "", errors.Wrapf(ctx, err, "skip partial transcript line failed")
		}
	}
	var lines []string
	for {
		line, readErr := reader.ReadString('\n')
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			if text := dtachRecordText(trimmed); text != "" {
				lines = append(lines, text)
			}
		}
		if readErr != nil {
			break
		}
	}
	joined := strings.Join(lines, "\n")
	if len(joined) > dtachTranscriptMaxChars {
		joined = joined[len(joined)-dtachTranscriptMaxChars:]
	}
	return joined, nil
}

// dtachRecordText returns the text of one transcript line (user or assistant
// message), "" for every other record.
func dtachRecordText(line string) string {
	var record transcriptRecord
	if err := json.Unmarshal([]byte(line), &record); err != nil {
		return ""
	}
	if record.Type != "user" && record.Type != "assistant" {
		return ""
	}
	var body struct {
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(record.Message, &body); err != nil {
		return ""
	}
	var blocks []contentBlock
	if err := json.Unmarshal(body.Content, &blocks); err == nil {
		var parts []string
		for _, block := range blocks {
			if block.Type == "text" && block.Text != "" {
				parts = append(parts, block.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	var plain string
	if err := json.Unmarshal(body.Content, &plain); err == nil {
		return plain
	}
	return ""
}
