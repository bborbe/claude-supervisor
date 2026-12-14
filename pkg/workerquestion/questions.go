// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package workerquestion

import "strconv"

// Question is one `AskUserQuestion` entry, flattened to what the router needs.
type Question struct {
	// Question is the prompt text.
	Question string `json:"question"`
	// Options are the option labels, in the order the question declared them.
	Options []string `json:"options"`
	// Multi is true for a multi-select question, whose answer names every selected label.
	Multi bool `json:"multi"`
}

// QuestionsOf decodes the tool input's questions, or returns nil when unreadable.
//
// ⚠️ **One unreadable entry discards the whole set, it does not skip the entry.** The Python
// returned `[]` the moment a question was not a dict, because a partially-decoded set is a
// wizard seen through a hole: the router would post one card for a question it can describe and
// silently drop the rest. A caller that gets nil must fall through to the modal.
func QuestionsOf(toolInput map[string]any) []Question {
	raw, ok := toolInput["questions"].([]any)
	if !ok {
		return nil
	}
	out := make([]Question, 0, len(raw))
	for _, entry := range raw {
		q, ok := entry.(map[string]any)
		if !ok {
			return nil
		}
		options := make([]string, 0, 4)
		if rawOptions, ok := q["options"].([]any); ok {
			for _, opt := range rawOptions {
				optMap, ok := opt.(map[string]any)
				if !ok {
					continue
				}
				if label, ok := optMap["label"].(string); ok {
					options = append(options, label)
				}
			}
		}
		out = append(out, Question{
			Question: pythonStr(q["question"]),
			Options:  options,
			Multi:    pythonTruthy(q["multiSelect"]),
		})
	}
	return out
}

// pythonStr mirrors Python's `str(value or "")`: absent, null, zero and false all render empty.
func pythonStr(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case bool:
		if !v {
			return ""
		}
		return "True"
	case float64:
		if v == 0 {
			return ""
		}
		return strconv.FormatFloat(v, 'g', -1, 64)
	default:
		return ""
	}
}

// pythonTruthy mirrors Python's `bool(...)` for the JSON shapes a payload can carry.
func pythonTruthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case float64:
		return v != 0
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	default:
		return true
	}
}
