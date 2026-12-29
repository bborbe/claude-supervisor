// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package selfexit

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
	"github.com/bborbe/claude-supervisor/pkg/reapcloser"
	"github.com/bborbe/claude-supervisor/pkg/sessionholds"
)

const (
	// verdictWait bounds the wait for the closer. The harness writes a message to
	// the transcript up to 0.3 s after it started the command that follows it.
	verdictWait = 3 * time.Second
	verdictPoll = 200 * time.Millisecond

	closeCommand = "vault-cli:session-close"
	youMarker    = "👤 You:"
)

// noPageReason decides for a session no task, goal or topic page records. With no
// page to read, the session's own clean close is the only proof, so this arm also
// asks what a page would have answered: does the operator hold the session, and
// does it leave work behind.
func (d Deps) noPageReason(ctx context.Context, sid string, target terminal) (reason, refusal string) {
	if why := d.closeVerdict(ctx, sid); why != "" {
		return "", fmt.Sprintf("no task, goal or topic carries claude_session_id %s and %s"+
			" — nothing proves the work is finished", sid, why)
	}
	if why := d.holdRefusal(ctx, sid, target.panes); why != "" {
		return "", why
	}
	if why := worktreeRefusal(ctx, target); why != "" {
		return "", why
	}
	return fmt.Sprintf("no page records session %s and its /%s ended clean", sid, closeCommand), ""
}

// closeVerdict reports why the transcript does not prove a clean close; "" when it
// does.
func (d Deps) closeVerdict(ctx context.Context, sid string) string {
	if !sessionIDPattern.MatchString(sid) {
		return "its id is not a session id"
	}
	paths := reapcloser.FindTranscripts(sid, d.projectsDir())
	if len(paths) != 1 {
		return fmt.Sprintf("its transcript is not readable (%d found)", len(paths))
	}
	deadline := time.Now().Add(d.VerdictWait)
	for {
		tail, err := reapcloser.TailLines(paths[0], reapcloser.ScanBytes)
		if err != nil {
			return fmt.Sprintf("its transcript is unreadable (%v)", err)
		}
		turn := readTurn(tail.Lines)
		switch {
		case !turn.closeRan:
			return fmt.Sprintf("/%s did not run in this turn", closeCommand)
		case turn.waiting > 0:
			return "a message is waiting for it"
		case turn.clean() && tail.NewestComplete:
			// A newest record still being written may take the closer back.
			return ""
		case !time.Now().Before(deadline):
			return fmt.Sprintf("/%s printed no clean closer in this turn (print `⚪ DONE` with `%s nothing`,"+
				" then run this command again)", closeCommand, youMarker)
		}
		select {
		case <-ctx.Done():
			return fmt.Sprintf("reading its transcript was interrupted (%v)", ctx.Err())
		case <-time.After(verdictPoll):
		}
	}
}

func (d Deps) projectsDir() string {
	config := firstNonEmpty(d.Getenv("CLAUDE_CONFIG_DIR"), filepath.Join(d.Home, ".claude"))
	return firstNonEmpty(d.Getenv("PROJECTS_DIR"), filepath.Join(config, "projects"))
}

// turn is what the session's current turn says about its close.
type turn struct {
	promptID string
	closeRan bool
	done     bool   // the newest state line is `⚪ DONE`
	you      string // the newest `👤 You:` value
	waiting  int    // messages queued since the close started and not delivered yet
}

func (t turn) clean() bool { return t.closeRan && t.done && strings.HasPrefix(t.you, "nothing") }

// startClose forgets what came before the turn's session-close. That includes the
// queue: one session in eleven misses a removal record somewhere, and counting from
// the start would keep it open for good. A message queued earlier still arrives.
func (t *turn) startClose() { *t = turn{promptID: t.promptID, closeRan: true} }

func (t *turn) forgetCloser() { t.done, t.you = false, "" }

type transcriptLine struct {
	Type      string `json:"type"`
	PromptID  string `json:"promptId"`
	Sidechain bool   `json:"isSidechain"`
	Compacted bool   `json:"isCompactSummary"`
	Operation string `json:"operation"`
	Message   struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	Attachment struct {
		Type string `json:"type"`
	} `json:"attachment"`
}

type transcriptBlock struct {
	Type  string `json:"type"`
	Text  string `json:"text"`
	Name  string `json:"name"`
	Input struct {
		Skill string `json:"skill"`
	} `json:"input"`
}

// typedClose matches the record of an operator typing the command. It is anchored,
// so a message that only quotes the command does not count.
var typedClose = regexp.MustCompile(
	`^\s*(<command-message>[^<]*</command-message>\s*)?<command-name>/` + closeCommand + `</command-name>`)

// readTurn folds the transcript's newest-first lines into the current turn. Only
// the main thread counts: a sub-agent's close or closer is not the session's.
func readTurn(newestFirst []string) turn {
	var current turn
	for _, raw := range slices.Backward(newestFirst) {
		var line transcriptLine
		if json.Unmarshal([]byte(raw), &line) != nil || line.Sidechain {
			continue
		}
		switch line.Type {
		case "user":
			// Every prompt has its own id, and the turn's tool results repeat it. A
			// compaction summary keeps the old id but starts the conversation anew.
			if line.Compacted || (line.PromptID != "" && line.PromptID != current.promptID) {
				current = turn{promptID: line.PromptID}
			}
			var text string
			if json.Unmarshal(line.Message.Content, &text) == nil && typedClose.MatchString(text) {
				current.startClose()
			}
		case "queue-operation":
			// A removal can belong to a message queued before the close.
			if line.Operation == "enqueue" {
				current.waiting++
			} else if current.waiting > 0 {
				current.waiting--
			}
		case "attachment":
			// A message that arrives mid-turn starts no turn of its own. A closer
			// printed before it did not answer it.
			if line.Attachment.Type == "queued_command" {
				current.forgetCloser()
			}
		case "assistant":
			var blocks []transcriptBlock
			if json.Unmarshal(line.Message.Content, &blocks) != nil {
				continue
			}
			for _, block := range blocks {
				current.add(block)
			}
		}
	}
	return current
}

func (t *turn) add(block transcriptBlock) {
	switch {
	case block.Type == "tool_use" && block.Name == "Skill" && strings.TrimPrefix(block.Input.Skill, "/") == closeCommand:
		t.startClose()
	case block.Type == "text":
		for line := range strings.Lines(block.Text) {
			t.readCloser(strings.Trim(line, " \t\r\n*`>"))
		}
	}
}

func (t *turn) readCloser(line string) {
	if value, ok := strings.CutPrefix(line, youMarker); ok {
		t.you = strings.TrimLeft(value, " \t*`")
		return
	}
	for _, state := range []string{"⚪ DONE", "🔵 READY", "🟡 WAITING", "🟢 ACTIVE", "🔴 BLOCKED"} {
		if strings.HasPrefix(line, state) {
			t.done = state == "⚪ DONE"
		}
	}
}

// holdRefusal refuses a session the operator holds, by id or by the Hold window
// its pane sits in. A hold that cannot be read refuses too.
func (d Deps) holdRefusal(ctx context.Context, sid string, panes []string) string {
	if err := sessionholds.Probe(ctx, d.Holds); err != nil {
		return fmt.Sprintf("the hold store is unreadable (%v) — an operator hold cannot be ruled out", err)
	}
	// sessionholds reads a broken role map as "no Hold window".
	if raw, err := os.ReadFile(d.Holds.RoleMapPath); err == nil && !json.Valid(raw) {
		return fmt.Sprintf("the role map %s is malformed — an operator hold cannot be ruled out", d.Holds.RoleMapPath)
	}
	snapshot := sessionholds.NewSnapshot(d.Holds)
	for _, name := range append([]string{sid}, panes...) {
		switch verdict, reason := snapshot.State(ctx, name); verdict {
		case sessionholds.NotHeld:
		case sessionholds.Held:
			return fmt.Sprintf("the operator holds this session (%s)", orNone(reason))
		default:
			return "the pane list is unreadable — an operator hold cannot be ruled out"
		}
	}
	return ""
}

// worktreeRefusal refuses uncommitted work only this session can own: with another
// live session in the same directory, the changes prove nothing about this one.
// Untracked files count, because new files are work too.
func worktreeRefusal(ctx context.Context, target terminal) string {
	verdict, tracked, untracked := managerfleet.WorktreeProbe(ctx, target.cwd)
	switch {
	case verdict == managerfleet.WorktreeUnknown:
		return fmt.Sprintf("the git state of %s is unreadable — uncommitted work cannot be ruled out", orNone(target.cwd))
	case target.sharers == 0 && len(tracked)+untracked > 0:
		return fmt.Sprintf("%s has %d uncommitted change(s) and no other live session works there",
			target.cwd, len(tracked)+untracked)
	}
	return ""
}
