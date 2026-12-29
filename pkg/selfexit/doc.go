// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package selfexit ends a finished session's own process, so its memory and its
// spawn-cap slot are released without anyone typing `/exit`.
//
// It refuses unless every condition holds, because a wrong exit kills work in
// flight. In order, first failure wins:
//
//  1. The session id is known and the session registry names its pid.
//  2. The session runs this command and has a terminal of its own (see
//     terminal.go). A headless worker has none: it inherits its spawner's
//     `$WEZTERM_PANE`, and ending that would kill the manager.
//  3. A task, goal or topic page proves the work is finished, handed over or
//     parked on a watched future instant (see anchor.go, park.go).
//     With no page at all, the session's own clean `/vault-cli:session-close` in the
//     current turn is the proof, unless the operator holds the session or it
//     leaves uncommitted work behind (see verdict.go). Being idle proves nothing.
//  4. The attention store holds no open question of this session (see gate.go).
//
// ⚠️ Closing the tab is not enough. A cc-* launcher runs claude under a dtach
// server, and killing the pane only kills the viewer: the session keeps running
// with no terminal, where nobody can type `/exit` into it. A dtach-held session is
// therefore ended by signalling its claude process, whether or not a tab shows it.
//
// The `exit` line is printed before the act, because ending the session usually
// ends this process too. When the act fails a `stay` line follows, so the last
// line and the exit code decide.
package selfexit
