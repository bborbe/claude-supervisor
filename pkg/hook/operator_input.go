// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hook

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// headlessEntrypoint is how Claude Code marks a session no person sits in front of.
const headlessEntrypoint = "sdk-cli"

// operatorInputRecord is the part of a transcript record that tells who wrote it.
type operatorInputRecord struct {
	Type         string       `json:"type"`
	Timestamp    time.Time    `json:"timestamp"`
	Entrypoint   string       `json:"entrypoint"`
	IsMeta       bool         `json:"isMeta"`
	PromptSource string       `json:"promptSource"`
	Origin       recordOrigin `json:"origin"`
	Message      struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	Attachment struct {
		Type   string       `json:"type"`
		Origin recordOrigin `json:"origin"`
		Prompt any          `json:"prompt"`
	} `json:"attachment"`
	ToolUseResult json.RawMessage `json:"toolUseResult"`
}

type recordOrigin struct {
	Kind string `json:"kind"`
}

// OperatorInput is what a transcript says about the operator's own words.
type OperatorInput struct {
	// Last is when they last wrote something, or the zero time.
	Last time.Time
	// Present reports that they wrote something and the session has not run headless
	// since. A session can move from a tab to headless and keep its transcript.
	Present bool
}

// ReadOperatorInput reads the operator's own words from a transcript.
//
// Three records count: a written message, a message written while the session was busy,
// and an answered question. A slash command does not, although Claude Code marks it
// as human too: the fleet starts its tabs with one, so it proves no operator.
// Nothing in a headless session counts.
func ReadOperatorInput(ctx context.Context, transcriptPath string) (OperatorInput, error) {
	file, err := os.Open(transcriptPath) //#nosec G304 -- the path comes from Claude Code's hook payload
	if err != nil {
		return OperatorInput{}, errors.Wrapf(ctx, err, "open transcript")
	}
	defer func() { _ = file.Close() }()
	var input OperatorInput
	reader := bufio.NewReaderSize(file, 1<<20)
	for {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return OperatorInput{}, errors.Wrapf(ctx, ctxErr, "read transcript")
		}
		line, err := reader.ReadBytes('\n')
		if at, ok := operatorInputAt(line); ok {
			input.Present = true
			if at.After(input.Last) {
				input.Last = at
			}
		} else if isHeadlessLine(line) {
			input.Present = false
		}
		if err == io.EOF {
			return input, nil
		}
		if err != nil {
			return OperatorInput{}, errors.Wrapf(ctx, err, "read transcript")
		}
	}
}

// isHeadlessLine reports a record written by a headless session, read from its
// entrypoint field rather than its raw bytes.
func isHeadlessLine(line []byte) bool {
	if !bytes.Contains(line, []byte(`"sdk-cli"`)) {
		return false
	}
	var record struct {
		Entrypoint string `json:"entrypoint"`
	}
	if err := json.Unmarshal(line, &record); err != nil {
		return false
	}
	return record.Entrypoint == headlessEntrypoint
}

// operatorInputAt returns the time of a record the operator wrote. The byte checks
// come first because a transcript can hold more than a hundred megabytes.
func operatorInputAt(line []byte) (time.Time, bool) {
	if !bytes.Contains(line, []byte(`"human"`)) && !bytes.Contains(line, []byte(`"answers"`)) {
		return time.Time{}, false
	}
	var record operatorInputRecord
	if err := json.Unmarshal(line, &record); err != nil {
		return time.Time{}, false
	}
	if record.Entrypoint == headlessEntrypoint || record.IsMeta {
		return time.Time{}, false
	}
	switch record.Type {
	case "user":
		written := record.Origin.Kind == "human" && isWrittenPrompt(record.PromptSource) &&
			!isCommandMessage(record.Message.Content)
		return record.Timestamp, written || hasAnswers(record.ToolUseResult)
	case "attachment":
		prompt, ok := record.Attachment.Prompt.(string)
		if !ok || strings.TrimSpace(prompt) == "" {
			return time.Time{}, false
		}
		return record.Timestamp, record.Attachment.Type == "queued_command" &&
			record.Attachment.Origin.Kind == "human" &&
			!isSlashPrompt(prompt)
	}
	return time.Time{}, false
}

// isCommandMessage reports a message whose content is a slash-command message,
// read from its content (a string or a list of blocks). A typed message that
// merely starts with `/` (a path, say) is the operator's word and counts.
func isCommandMessage(content json.RawMessage) bool {
	if len(content) == 0 {
		return false
	}
	var text string
	if err := json.Unmarshal(content, &text); err != nil {
		var blocks []struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(content, &blocks); err != nil {
			return false
		}
		for _, block := range blocks {
			text += block.Text
		}
	}
	return strings.HasPrefix(strings.TrimSpace(text), "<command-")
}

// slashCommand matches a slash command word: `/name` or `/plugin:name`. A path
// (`/tmp/x unflag it`) is not one, so a busy prompt holding a path counts as the
// operator's word, as a typed one does.
var slashCommand = regexp.MustCompile(`^/[A-Za-z][A-Za-z0-9:_-]*(\s|$)`)

// isSlashPrompt reports a busy prompt that is a slash command or a command message.
func isSlashPrompt(prompt string) bool {
	trimmed := strings.TrimSpace(prompt)
	return slashCommand.MatchString(trimmed) || strings.HasPrefix(trimmed, "<command-")
}

// isWrittenPrompt reports a prompt that was typed, typed ahead, or accepted from a
// suggestion. A slash command has no source.
func isWrittenPrompt(source string) bool {
	switch source {
	case "typed", "queued", "suggestion_accepted":
		return true
	}
	return false
}

// hasAnswers reports the result of a question that was answered in the session.
func hasAnswers(result json.RawMessage) bool {
	var fields struct {
		Questions []json.RawMessage          `json:"questions"`
		Answers   map[string]json.RawMessage `json:"answers"`
	}
	if err := json.Unmarshal(result, &fields); err != nil {
		return false
	}
	return len(fields.Questions) > 0 && len(fields.Answers) > 0
}
