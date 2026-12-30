// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
)

// MultiplexerTmux is the PTY multiplexer the wrapper can own. It is the only
// one implemented; dtach and abduco are not installed on the operator's machine
// (decision record 2026-12-15).
const MultiplexerTmux = "tmux"

// tmuxBin is the tmux binary. A package variable so a test can substitute it.
var tmuxBin = "tmux"

const (
	// ptySocketName is the tmux socket inside the session's own state directory.
	// Kept short because macOS limits a unix socket path to ~104 bytes and the
	// directory already carries a 36-char uuid.
	ptySocketName = "mux.sock"
	// ptySessionWidth and ptySessionHeight match the decision record's measured
	// tmux session; the tab resizes its own view on attach.
	ptySessionWidth  = 200
	ptySessionHeight = 50
	// ptyServerStartDeadline bounds the wait for the foreground tmux server to
	// answer on its socket before the spawn is refused.
	ptyServerStartDeadline = 3 * time.Second
	// ptyServerPollInterval is how often the start wait and the session watcher
	// probe tmux.
	ptyServerPollInterval = 50 * time.Millisecond
	// ptyWatchInterval is how often a live PTY session's tmux session is checked
	// so a claude exit settles the wrapper record.
	ptyWatchInterval = 2 * time.Second
)

// MultiplexerRecord is the durable pointer to a wrapper-owned PTY multiplexer.
//
// The wrapper spawns `tmux -D -S <Socket>` as its own child, so the server's
// parent pid is the daemon pid (a daemonizing `tmux new-session -d` reparents
// the server to pid 1, which fails that observation). ServerPID is the pid of
// that foreground server; ChildPID on the session record is the same pid.
type MultiplexerRecord struct {
	// Kind is the multiplexer implementation, currently always MultiplexerTmux.
	Kind string `json:"kind"`
	// Socket is the multiplexer's control socket path inside the session state
	// directory.
	Socket string `json:"socket"`
	// ServerPID is the multiplexer server process's pid; its parent is the
	// daemon that spawned it.
	ServerPID int `json:"server_pid"`
	// SessionName is the multiplexer session the interactive claude runs in.
	SessionName string `json:"session_name"`
	// StartedAt is when the multiplexer server was spawned.
	StartedAt time.Time `json:"started_at"`
}

// ptyEnv is the environment the wrapper-owned multiplexer runs under.
//
// It starts from the same env a headless child gets (inherited environment plus
// the launcher overrides) and drops every variable that would make the
// interactive claude register under the daemon's own session identity. The
// decision record ran the interactive child with exactly these unset.
func ptyEnv(inherited []string, options SpawnOptions) []string {
	base := spawnEnv(inherited, launcherEnv(options))
	scrubbed := make(map[string]string, len(base))
	for _, entry := range base {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch key {
		case "CLAUDECODE",
			"CLAUDE_CODE_ENTRYPOINT",
			"CLAUDE_CODE_SESSION_ID",
			"CLAUDE_CODE_CHILD_SESSION",
			"CLAUDE_CODE_MESSAGING_SOCKET",
			"CLAUDE_CODE_MESSAGING_TOKEN",
			"CLAUDE_CODE_EXECPATH",
			"CLAUDE_CODE_FORCE_SESSION_PERSISTENCE":
			continue
		}
		scrubbed[key] = value
	}
	return childEnv(nil, scrubbed)
}

// ptyInnerCommand renders the shell command tmux runs in the pane: the launcher
// (or the bare claude binary) with the session id pinned so the transcript and
// the wrapper record share one key.
//
// A resume is prefixed with the same CC_SUPERVISOR_RESUME export BuildTabInner
// writes, so the launcher's cc_hold_hand_resume skips the operator hand-resume
// hold on a session the wrapper owns. It is written into the command rather than
// left to ptyEnv: the export is visible in the command itself, matching the tab
// path, and does not depend on the tmux server passing its env into the pane.
func ptyInnerCommand(bin string, id string, options SpawnOptions) string {
	var builder strings.Builder
	if options.Resume != "" {
		builder.WriteString("export CC_SUPERVISOR_RESUME=1; ")
	}
	builder.WriteString(shellQuote(bin))
	if options.Resume != "" {
		builder.WriteString(" --resume ")
		builder.WriteString(shellQuote(options.Resume))
	} else {
		builder.WriteString(" --session-id ")
		builder.WriteString(shellQuote(id))
	}
	// Under a launcher the script owns --permission-mode (from
	// CC_PERMISSION_MODE, set by launcherEnv), and a second copy is a duplicate
	// flag the CLI resolves by position.
	if options.Launcher == "" {
		builder.WriteString(" --permission-mode ")
		builder.WriteString(shellQuote(childPermissionMode(options)))
		if options.Model != "" {
			builder.WriteString(" --model ")
			builder.WriteString(shellQuote(options.Model))
		}
	}
	if len(options.AllowedTools) > 0 {
		builder.WriteString(" --allowedTools ")
		builder.WriteString(shellQuote(strings.Join(options.AllowedTools, ",")))
	}
	// Under a launcher the script brings its own MCP config, the same rule
	// buildArgs applies to a headless child.
	if options.Launcher == "" && len(options.MCPConfigs) > 0 {
		builder.WriteString(" --mcp-config")
		for _, config := range options.MCPConfigs {
			builder.WriteString(" ")
			builder.WriteString(shellQuote(config))
		}
	}
	if options.Label != "" {
		builder.WriteString(" --name ")
		builder.WriteString(shellQuote(options.Label))
	}
	return builder.String()
}

// validatePTYOptions refuses spawn options an interactive PTY child cannot
// honour, so a caller is told rather than having the option silently dropped.
func validatePTYOptions(ctx context.Context, options SpawnOptions) error {
	if options.Policy != "" {
		return errors.Wrapf(
			ctx,
			ErrInvalidSpawnOptions,
			"policy reaches a headless worker only — an interactive PTY child answers its "+
				"own prompts, so a policy handed to one would never be consulted",
		)
	}
	if options.PermissionPrompt != "" {
		return errors.Wrapf(
			ctx,
			ErrInvalidSpawnOptions,
			"permission_prompt reaches a headless worker only — an interactive PTY child "+
				"answers its own prompts",
		)
	}
	return nil
}

// validateMultiplexer refuses a multiplexer the wrapper cannot own.
func validateMultiplexer(ctx context.Context, name string) error {
	if name == MultiplexerTmux {
		return nil
	}
	return errors.Wrapf(
		ctx,
		ErrInvalidSpawnOptions,
		"multiplexer %q is not supported — the wrapper owns %q only",
		name,
		MultiplexerTmux,
	)
}

// spawnPTY starts an interactive claude under a wrapper-owned tmux server.
//
// The lifecycle:
//  1. the session's state directory and record are created (Create),
//  2. `tmux -D -S <socket>` runs as a foreground server child of this daemon
//     (Setsid so a launchd group kill cannot reach it, ppid still this daemon),
//  3. `tmux -S <socket> new-session -d ...` creates the pane running the launcher
//     with the session id pinned,
//  4. the record is saved with the socket and server pid, and the child is
//     registered in s.sessions so List/Get report it.
//
// The child has no stream-json event stream: its generating/idle state is
// derived from the transcript's last turn marker by watchPTYState (decision
// record 2026-12-15). Until the transcript carries a marker the session reads
// StateIdle once the pane exists.
func (s *supervisor) spawnPTY(ctx context.Context, id string, options SpawnOptions) (*Session, error) {
	if err := validateMultiplexer(ctx, options.Multiplexer); err != nil {
		return nil, err
	}
	if err := validateEnv(ctx, options.Env); err != nil {
		return nil, err
	}
	if err := validateArgv(ctx, options); err != nil {
		return nil, err
	}
	if err := validatePTYOptions(ctx, options); err != nil {
		return nil, err
	}
	if options.Launcher == "" {
		options.Model = childModel(id, options.Model)
	}
	startedAt := s.now.Now().Time().UTC()
	files, err := s.store.Create(ctx, SessionRecord{
		ID:        id,
		Cwd:       options.Cwd,
		Options:   options,
		Vault:     options.Vault,
		StartedAt: startedAt,
	})
	if err != nil {
		return nil, err
	}
	// The FIFO and events file are unused on the PTY path; close the daemon's
	// copies at once so nothing holds them open.
	_ = files.Stdin.Close()
	_ = files.ChildStdin.Close()
	_ = files.EventsWriter.Close()

	socket := filepath.Join(s.store.Dir(id), ptySocketName)
	sessionName := "cw-" + id
	env := ptyEnv(os.Environ(), options)

	// exec.Command, never CommandContext: the multiplexer is bound to the
	// daemon's lifetime, not to one request (the headless child's same rule).
	// #nosec G204 -- tmuxBin is a package constant (a test may substitute it) and
	// socket/cwd are derived from the daemon's own state directory and the
	// caller's validated spawn options.
	server := exec.Command(tmuxBin, "-D", "-S", socket)
	server.Dir = options.Cwd
	server.Env = env
	// Setsid detaches the server from this process's group so a launchd group
	// signal cannot reach it; the parent pid stays this daemon's pid.
	server.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := server.Start(); err != nil {
		_ = s.store.Remove(ctx, id)
		return nil, errors.Wrapf(ctx, err, "start tmux server failed")
	}
	cleanup := func() {
		_ = syscall.Kill(server.Process.Pid, syscall.SIGKILL)
		_, _ = server.Process.Wait()
		_ = s.store.Remove(ctx, id)
	}
	if err := waitForTmuxServer(ctx, socket, server.Process.Pid, s.now); err != nil {
		cleanup()
		return nil, err
	}
	inner := ptyInnerCommand(childBinary(s.claudeBin, options), id, options)
	if err := tmuxNewSession(ctx, socket, sessionName, options.Cwd, inner); err != nil {
		cleanup()
		return nil, err
	}

	serverPID := server.Process.Pid
	record, childStart := s.newSessionRecord(id, serverPID, options)
	record.Multiplexer = &MultiplexerRecord{
		Kind:        MultiplexerTmux,
		Socket:      socket,
		ServerPID:   serverPID,
		SessionName: sessionName,
		StartedAt:   startedAt,
	}
	if err := s.store.Save(ctx, record); err != nil {
		// The multiplexer is already running; killing it would orphan nothing but
		// would lose a session the caller was told about. Log and keep it, like the
		// headless path.
		log.Printf("WARNING: PTY session %s is not adoptable: %v", id, err)
	}

	c := s.newPTYChild(id, serverPID, childStart, options, record, startedAt)
	s.mutex.Lock()
	s.sessions[id] = c
	s.mutex.Unlock()
	//nolint:gosec // the multiplexer outlives every request; there is no request ctx to inherit
	go s.watchPTY(id, socket, sessionName, serverPID, server)
	//nolint:gosec // the watcher follows the child for its lifetime, not the request
	go s.watchPTYState(id, options.Cwd)
	return c.snapshot(), nil
}

// newPTYChild builds the in-memory child for a wrapper-owned PTY session.
func (s *supervisor) newPTYChild(
	id string,
	serverPID int,
	childStart time.Time,
	options SpawnOptions,
	record SessionRecord,
	startedAt time.Time,
) *child {
	return &child{
		id:           id,
		owner:        s,
		pid:          serverPID,
		procStart:    childStart,
		now:          s.now,
		subscribers:  map[int]chan Event{},
		tailDone:     make(chan struct{}),
		ledger:       s.ledger,
		exitRecorder: s.exitRecorder,
		ctx:          s.ctx,
		session: Session{
			ID:          id,
			State:       StateIdle,
			Controls:    []Control{},
			Cwd:         options.Cwd,
			Mode:        SpawnModeInteractive,
			Role:        options.Role,
			Owner:       options.Owner,
			Launcher:    options.Launcher,
			StartedAt:   startedAt,
			Multiplexer: record.Multiplexer,
		},
	}
}

// adoptedPTYChild rebuilds the in-memory child for a wrapper-owned PTY session
// that survived a daemon restart.
func (s *supervisor) adoptedPTYChild(record SessionRecord, currentStart time.Time) *child {
	return &child{
		id:           record.ID,
		owner:        s,
		pid:          record.Multiplexer.ServerPID,
		procStart:    currentStart,
		now:          s.now,
		subscribers:  map[int]chan Event{},
		tailDone:     make(chan struct{}),
		ledger:       s.ledger,
		exitRecorder: s.exitRecorder,
		ctx:          s.ctx,
		session: Session{
			ID:          record.ID,
			State:       StateIdle,
			Controls:    []Control{},
			Cwd:         record.Cwd,
			Mode:        SpawnModeInteractive,
			Role:        record.Options.Role,
			Launcher:    record.Options.Launcher,
			StartedAt:   record.StartedAt,
			Multiplexer: record.Multiplexer,
		},
	}
}

// watchPTY settles the child when the multiplexer server or its tmux session
// ends.
//
// `tmux -D` turns exit-empty off, so the server outlives its last session; when
// the claude process exits the tmux session disappears while the server stays.
// The watcher therefore polls the session and kills the now-empty server.
func (s *supervisor) watchPTY(
	id string,
	socket string,
	sessionName string,
	serverPID int,
	cmd *exec.Cmd,
) {
	for {
		if s.ctx != nil {
			select {
			case <-s.ctx.Done():
				return
			case <-time.After(ptyWatchInterval):
			}
		} else {
			time.Sleep(ptyWatchInterval)
		}
		if !processAlive(serverPID) {
			break
		}
		if !tmuxHasSession(socket, sessionName) {
			// Kill through the socket, never by pid: a reused pid would signal an
			// unrelated process, while a dead socket fails harmlessly.
			// #nosec G204 -- tmuxBin is a package constant and socket is in the
			// daemon's own state directory.
			_ = exec.Command(tmuxBin, "-N", "-S", socket, "kill-server").Run()
			break
		}
	}
	var exitCode *int
	var exitSignal syscall.Signal
	if cmd != nil {
		err := cmd.Wait()
		code := 0
		if cmd.ProcessState != nil {
			code = cmd.ProcessState.ExitCode()
		}
		exitCode = &code
		// ⚠️ ExitCode() collapses a signal kill to -1. The signal itself lives only
		// in the WaitStatus, and this is the only place that holds it — the same
		// rule `watch` applies to a headless child. Without it a signalled PTY
		// session records `signal=unavailable(no-wait-status)`.
		exitSignal = signalFromExitErr(err)
	}
	s.mutex.RLock()
	c := s.sessions[id]
	s.mutex.RUnlock()
	if c != nil {
		if exitSignal != 0 {
			c.mutex.Lock()
			c.exitSignal = exitSignal
			c.mutex.Unlock()
		}
		c.reap(exitCode)
	}
}

// waitForTmuxServer polls the socket until the foreground server answers and
// proves it is the server this spawn started.
//
// `-N` is load-bearing: without it a client command against a socket whose
// server never came up auto-starts a NEW daemonized server, so the probe would
// report success against a process the wrapper does not own and whose pid is not
// the recorded ServerPID. The process-alive check and the pid equality check are
// the two halves of the proof.
func waitForTmuxServer(
	ctx context.Context,
	socket string,
	serverPID int,
	now libtime.CurrentDateTimeGetter,
) error {
	deadline := now.Now().Time().Add(ptyServerStartDeadline)
	for {
		if !processAlive(serverPID) {
			return errors.Errorf(
				ctx,
				"tmux server pid %d exited before answering on %s",
				serverPID,
				socket,
			)
		}
		// #nosec G204 -- tmuxBin is a package constant and socket is a path in
		// the daemon's own state directory.
		if output, err := exec.Command(
			tmuxBin, "-N", "-S", socket, "display-message", "-p", "#{pid}",
		).Output(); err == nil {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(output))); convErr == nil && pid == serverPID {
				return nil
			}
		}
		if now.Now().Time().After(deadline) {
			return errors.Errorf(
				ctx,
				"tmux server pid %d did not answer on %s within %s",
				serverPID,
				socket,
				ptyServerStartDeadline,
			)
		}
		select {
		case <-ctx.Done():
			return errors.Wrapf(ctx, ctx.Err(), "waiting for tmux server on %s failed", socket)
		case <-time.After(ptyServerPollInterval):
		}
	}
}

// tmuxNewSession creates the detached tmux session on the wrapper-owned server.
func tmuxNewSession(ctx context.Context, socket, sessionName, cwd, inner string) error {
	args := []string{
		"-N", "-S", socket,
		"new-session", "-d",
		"-s", sessionName,
		"-x", strconv.Itoa(ptySessionWidth),
		"-y", strconv.Itoa(ptySessionHeight),
		"-c", cwd,
		inner,
	}
	// #nosec G204 -- tmuxBin is a package constant; every argument is built from
	// the daemon's own state directory, an internally generated session id and the
	// single-quoted inner command.
	if output, err := exec.Command(tmuxBin, args...).CombinedOutput(); err != nil {
		return errors.Wrapf(
			ctx,
			err,
			"tmux new-session failed: %s",
			strings.TrimSpace(string(output)),
		)
	}
	return nil
}

// tmuxHasSession reports whether the named tmux session exists on socket.
func tmuxHasSession(socket, sessionName string) bool {
	// #nosec G204 -- tmuxBin is a package constant; socket is in the daemon's own
	// state directory and sessionName is "cw-" + an internally generated uuid.
	return exec.Command(tmuxBin, "-N", "-S", socket, "has-session", "-t", sessionName).Run() == nil
}
