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
	"path/filepath"
	"strings"
	"syscall"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
)

// TabProof is the transcript entry that shows a session received a message.
type TabProof struct {
	// Offset is where the entry starts in the transcript.
	Offset int64
	// At is the entry's own timestamp, nil when it carries none.
	At *libtime.DateTime
}

// TabTurn is what the transcript shows about a received message, and how far it
// has been read.
type TabTurn struct {
	// Offset is where the next reading continues.
	Offset int64
	// Taken reports that a turn contains the message, rather than the queue.
	Taken bool
	// TakenBack reports that the person at the keyboard pulled the queued message
	// back into the input box.
	TakenBack bool
	// Ended reports that the turn containing the message ended, at EndedAt.
	Ended   bool
	EndedAt *libtime.DateTime
}

// TabTranscripts reads what Claude Code itself recorded about a session. It is
// the only proof of a delivery: an input box that became empty looks the same for
// a message that was taken and one that was swallowed.
type TabTranscripts interface {
	// Size returns the transcript's size, 0 when the session has none yet.
	Size(ctx context.Context, sessionID string) (int64, error)
	// Find looks for text from offset on. It returns nil when the transcript does
	// not hold it, and the offset where the next search continues.
	Find(ctx context.Context, sessionID string, offset int64, text string) (*TabProof, int64, error)
	// Follow continues turn, first made with the proof's offset.
	Follow(ctx context.Context, sessionID string, turn TabTurn, text string) (TabTurn, error)
	// ContinuedAs returns the session that sessionID went on as, "" when it did not
	// or when it was used again since.
	ContinuedAs(ctx context.Context, sessionID string) (string, error)
}

// NewTabTranscripts creates a TabTranscripts over Claude Code's projects directory.
func NewTabTranscripts(projectsDir string) TabTranscripts {
	return &tabTranscripts{projectsDir: projectsDir}
}

type tabTranscripts struct {
	projectsDir string
}

func (t *tabTranscripts) Size(ctx context.Context, sessionID string) (int64, error) {
	_, size, err := t.locate(ctx, sessionID)
	return size, err
}

func (t *tabTranscripts) Find(
	ctx context.Context,
	sessionID string,
	offset int64,
	text string,
) (*TabProof, int64, error) {
	var proof *TabProof
	next, err := t.scan(ctx, sessionID, offset, func(start int64, entry tabTranscriptEntry) bool {
		// A queue entry sometimes comes without its text. The entry that takes the
		// message out of the queue then is the first to show it.
		if !entry.isTurn(text) && !entry.isQueued(text) && !entry.isTakenFromQueue(text) {
			return true
		}
		proof = &TabProof{Offset: start, At: entry.at(ctx)}
		return false
	})
	return proof, next, err
}

func (t *tabTranscripts) Follow(
	ctx context.Context,
	sessionID string,
	turn TabTurn,
	text string,
) (TabTurn, error) {
	next, err := t.scan(ctx, sessionID, turn.Offset, func(_ int64, entry tabTranscriptEntry) bool {
		switch {
		case turn.Taken:
			if entry.Type == "system" && entry.Subtype == "turn_duration" {
				turn.Ended = true
				turn.EndedAt = entry.at(ctx)
			}
		case entry.isTurn(text), entry.isTakenFromQueue(text):
			turn.Taken = true
			if entry.Type == "system" {
				// A command that never reaches the model has no turn that could end.
				turn.Ended = true
				turn.EndedAt = entry.at(ctx)
			}
		case entry.Type == "queue-operation" && entry.Operation == "popAll":
			turn.TakenBack = true
		}
		// Text pulled back is the person's. What becomes of it is not followed.
		return !turn.Ended && !turn.TakenBack
	})
	turn.Offset = next
	return turn, err
}

// tabTranscriptTail is how much of a transcript's end ContinuedAs reads. Only a few
// small entries follow the one it looks for.
const tabTranscriptTail = 256 << 10

func (t *tabTranscripts) ContinuedAs(ctx context.Context, sessionID string) (string, error) {
	_, size, err := t.locate(ctx, sessionID)
	if err != nil {
		return "", err
	}
	next := ""
	// The tail may begin inside an entry. That piece is no JSON and is skipped.
	_, err = t.scan(ctx, sessionID, max(0, size-tabTranscriptTail), func(_ int64, entry tabTranscriptEntry) bool {
		switch entry.Type {
		case "continued-in":
			next = entry.ContinuedInSessionID
		case "user", "assistant":
			next = ""
		}
		return true
	})
	if err != nil {
		return "", err
	}
	return next, nil
}

// scan reads the complete entries from offset on until visit returns false, and
// returns where the next reading continues.
func (t *tabTranscripts) scan(
	ctx context.Context,
	sessionID string,
	offset int64,
	visit func(start int64, entry tabTranscriptEntry) bool,
) (int64, error) {
	path, size, err := t.locate(ctx, sessionID)
	if err != nil {
		return offset, err
	}
	if size < offset {
		return offset, errors.Errorf(ctx,
			"transcript of session %s has %d bytes, less than the %d already seen", sessionID, size, offset)
	}
	if size == offset {
		return offset, nil
	}
	file, err := os.Open(path) // #nosec G304 G703 -- found in the projects directory under a session id from the registry
	if err != nil {
		return offset, errors.Wrapf(ctx, err, "open transcript %s failed", path)
	}
	defer file.Close()
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return offset, errors.Wrapf(ctx, err, "seek transcript %s failed", path)
	}
	reader := bufio.NewReader(file)
	for {
		if ctx.Err() != nil {
			return offset, errors.Wrap(ctx, ctx.Err(), "read transcript cancelled")
		}
		line, err := reader.ReadBytes('\n')
		if err == io.EOF {
			// A last line without its end is still being written.
			return offset, nil
		}
		if err != nil {
			return offset, errors.Wrapf(ctx, err, "read transcript %s failed", path)
		}
		start := offset
		offset += int64(len(line))
		var entry tabTranscriptEntry
		if json.Unmarshal(line, &entry) != nil {
			continue
		}
		if !visit(start, entry) {
			return offset, nil
		}
	}
}

// locate returns the session's transcript and its size, "" and 0 when it has none.
//
// The file is found by session id, never derived from a working directory: a
// launcher changes the directory after the session was started. A session that
// moved leaves a copy behind, so the one written last counts. Every read error is
// reported, because "no transcript" means "search from the start".
func (t *tabTranscripts) locate(ctx context.Context, sessionID string) (string, int64, error) {
	projects, err := os.ReadDir(t.projectsDir)
	if os.IsNotExist(err) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, errors.Wrap(ctx, err, "list transcript directories failed")
	}
	path := ""
	var newest os.FileInfo
	for _, project := range projects {
		candidate := filepath.Join(t.projectsDir, project.Name(), sessionID+".jsonl")
		// #nosec G703 -- a file name under the projects directory; the id is a registered session's.
		info, err := os.Stat(candidate)
		if os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		if err != nil {
			return "", 0, errors.Wrapf(ctx, err, "stat transcript %s failed", candidate)
		}
		if newest == nil || info.ModTime().After(newest.ModTime()) {
			path, newest = candidate, info
		}
	}
	if newest == nil {
		return "", 0, nil
	}
	return path, newest.Size(), nil
}

// tabTranscriptEntry is the part of a transcript entry that is read here.
type tabTranscriptEntry struct {
	Type        string          `json:"type"`
	Subtype     string          `json:"subtype"`
	Operation   string          `json:"operation"`
	Timestamp   string          `json:"timestamp"`
	IsMeta      bool            `json:"isMeta"`
	IsSidechain bool            `json:"isSidechain"`
	Content     json.RawMessage `json:"content"`
	// ContinuedInSessionID is set in a continued-in entry.
	ContinuedInSessionID string `json:"continuedInSessionId"`
	Message              struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	Attachment struct {
		Type   string          `json:"type"`
		Prompt json.RawMessage `json:"prompt"`
	} `json:"attachment"`
}

func (e tabTranscriptEntry) at(ctx context.Context) *libtime.DateTime {
	at, err := libtime.ParseDateTime(ctx, e.Timestamp)
	if err != nil {
		return nil
	}
	return at
}

// isTurn reports whether the session took text as a turn, or ran it as a command.
//
// A command that never reaches the model (`/color`, `/rename`) is recorded as a
// system entry and not as the user's.
func (e tabTranscriptEntry) isTurn(text string) bool {
	if e.Type == "system" && e.Subtype == "local_command" {
		command, ok := tabEntryText(e.Content)
		return ok && !e.IsSidechain && sameTabText(tabCommandLine(command), text)
	}
	if e.Type != "user" || e.IsMeta || e.IsSidechain {
		return false
	}
	taken, ok := tabEntryText(e.Message.Content)
	return ok && (sameTabText(taken, text) || sameTabText(tabCommandLine(taken), text))
}

// isQueued reports whether a busy session put text into its queue. Without this
// entry a message sent during a turn would look lost until the turn is over.
func (e tabTranscriptEntry) isQueued(text string) bool {
	return e.Type == "queue-operation" && e.Operation == "enqueue" && e.quotes(e.Content, text)
}

// isTakenFromQueue reports whether queued text went into the running turn.
func (e tabTranscriptEntry) isTakenFromQueue(text string) bool {
	if e.Type == "queue-operation" && e.Operation == "remove" {
		return e.quotes(e.Content, text)
	}
	return e.Type == "attachment" && e.Attachment.Type == "queued_command" &&
		e.quotes(e.Attachment.Prompt, text)
}

func (e tabTranscriptEntry) quotes(content json.RawMessage, text string) bool {
	quoted, ok := tabEntryText(content)
	return ok && sameTabText(quoted, text)
}

// tabEntryText returns an entry's text when text is all it holds: a string, or a
// list with one text block.
func tabEntryText(content json.RawMessage) (string, bool) {
	var text string
	if len(content) == 0 || string(content) == "null" {
		return "", false
	}
	if json.Unmarshal(content, &text) == nil {
		return text, true
	}
	var blocks []contentBlock
	if json.Unmarshal(content, &blocks) != nil || len(blocks) != 1 || blocks[0].Type != "text" {
		return "", false
	}
	return blocks[0].Text, true
}

// tabCommandLine rebuilds the line of a slash command from its entry, "" when the
// entry is no command.
func tabCommandLine(text string) string {
	name, ok := tabTag(text, "command-name")
	if !ok {
		return ""
	}
	arguments, _ := tabTag(text, "command-args")
	return name + " " + arguments
}

func tabTag(text string, name string) (string, bool) {
	_, rest, ok := strings.Cut(text, "<"+name+">")
	if !ok {
		return "", false
	}
	value, _, ok := strings.Cut(rest, "</"+name+">")
	return strings.TrimSpace(value), ok
}

// sameTabText compares for equality, never for containment: a longer message that
// quotes this one is another message. Only the space around the text is ignored,
// the input box does not keep it.
func sameTabText(a string, b string) bool {
	return strings.TrimSpace(a) == strings.TrimSpace(b)
}
