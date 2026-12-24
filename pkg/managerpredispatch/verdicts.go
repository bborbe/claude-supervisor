// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

const abbreviationMarker = "…"

var verdictsNeedingReason = map[string]bool{
	"needs-you": true,
	"unfixable": true,
	"below-bar": true,
	"reframe":   true,
}

func verdictsShapeError(parsed any, stored any) string {
	object, ok := parsed.(*jsonObject)
	if !ok || object.len() == 0 {
		return "verdicts must be a non-empty JSON object"
	}
	storedObject, _ := stored.(*jsonObject)
	if storedObject == nil {
		storedObject = newJSONObject()
	}
	for _, name := range object.keys {
		entry := object.vals[name]
		if strings.TrimSpace(name) == "" {
			return "each key must be a non-blank task name"
		}
		if strings.Contains(name, abbreviationMarker) {
			return "entry " + pyRepr(name) + " carries the abbreviation marker " +
				pyRepr(abbreviationMarker) + " — a name rendered short is not a name, and " +
				"guessing its remainder is what stored stale titles; read the row's own " +
				"title and re-send it"
		}
		entryObject, isObject := entry.(*jsonObject)
		if !isObject {
			return "entry " + pyRepr(name) + " must be an object"
		}
		verdict, ok := entryObject.get("verdict")
		verdictText, isString := verdict.(string)
		if !ok || !isString || strings.TrimSpace(verdictText) == "" {
			return "entry " + pyRepr(name) + " must carry a non-blank verdict"
		}
		score, hasScore := entryObject.get("score")
		if hasScore && score != nil {
			if !isJSONInteger(score) {
				return "entry " + pyRepr(name) + " score must be an integer or null"
			}
		}
		key, hasKey := entryObject.get("content_key")
		keyText, keyIsString := key.(string)
		if !hasKey || !keyIsString || strings.TrimSpace(keyText) == "" {
			return "entry " + pyRepr(name) + " must carry a non-blank content_key"
		}
		reason, hasReason := entryObject.get("reason")
		if verdictsNeedingReason[verdictText] {
			if !carriedForward(storedObject, name, key) {
				reasonText, reasonIsString := reason.(string)
				if !hasReason || !reasonIsString || strings.TrimSpace(reasonText) == "" {
					return "entry " + pyRepr(name) + " is " + pyRepr(verdictText) +
						" and must carry a non-blank reason — the auditor's own words " +
						"are what the operator is handed"
				}
			}
		} else if hasReason && reason != nil {
			if _, isString := reason.(string); !isString {
				return "entry " + pyRepr(name) + " reason must be a string when present"
			}
		}
	}
	return ""
}

func isJSONInteger(value any) bool {
	number, ok := value.(json.Number)
	if !ok {
		return false
	}
	text := number.String()
	if strings.ContainsAny(text, ".eE") {
		return false
	}
	_, err := strconv.ParseInt(text, 10, 64)
	return err == nil
}

func carriedForward(stored *jsonObject, name string, key any) bool {
	prior, ok := stored.get(name)
	if !ok {
		return false
	}
	priorObject, ok := prior.(*jsonObject)
	if !ok {
		return false
	}
	priorKey, ok := priorObject.get("content_key")
	if !ok {
		return false
	}
	priorText, priorIsString := priorKey.(string)
	keyText, keyIsString := key.(string)
	return priorIsString && keyIsString && priorText == keyText
}

func verdictsGrandfathered(parsed any, stored any) []string {
	object, ok := parsed.(*jsonObject)
	if !ok {
		return []string{}
	}
	storedObject, _ := stored.(*jsonObject)
	if storedObject == nil {
		storedObject = newJSONObject()
	}
	out := []string{}
	for _, name := range object.keys {
		entry := object.vals[name]
		entryObject, isObject := entry.(*jsonObject)
		if !isObject {
			continue
		}
		verdict, _ := entryObject.get("verdict")
		verdictText, _ := verdict.(string)
		if !verdictsNeedingReason[verdictText] {
			continue
		}
		reason, _ := entryObject.get("reason")
		if pyTruthy(reason) && strings.TrimSpace(pyString(reason)) != "" {
			continue
		}
		key, _ := entryObject.get("content_key")
		if carriedForward(storedObject, name, key) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func deriveVerdictNames(
	parsed *jsonObject,
	index map[string]string,
	strict bool,
	stderr io.Writer,
) (*jsonObject, string, map[string]string) {
	out := newJSONObject()
	source := map[string]string{}
	renamed := map[string]string{}
	for _, name := range parsed.keys {
		entry := parsed.vals[name]
		if strings.Contains(name, abbreviationMarker) {
			out.set(name, entry)
			continue
		}
		stem := name
		if strings.HasSuffix(strings.ToLower(stem), ".md") {
			stem = stem[:len(stem)-3]
		}
		found := index[strings.ToLower(stem+".md")]
		title := stem
		if found != "" {
			// The index value is the page path relative to the tasks directory:
			// "Archived.md" for a live page or "archive/2026/12/01/Archived.md"
			// for an archived one. The verdict key is always the base title.
			title = pythonSplitextBase(pythonBasename(found))
		}
		if out.has(title) {
			if !strict {
				fmt.Fprintf(stderr,
					"note: stored cache holds %s and %s, both naming %s — keeping %s; "+
						"if that is not the entry this payload matches, the write is "+
						"refused for a missing reason\n",
					pyRepr(source[title]), pyRepr(name), pyRepr(title), pyRepr(source[title]))
				continue
			}
			return parsed, pyRepr(name) + " and " + pyRepr(source[title]) +
				" both name " + pyRepr(title) + " — one row cannot carry two verdicts", map[string]string{}
		}
		out.set(title, entry)
		source[title] = name
		if title != name {
			renamed[title] = name
		}
	}
	return out, "", renamed
}

// pythonSplitextBase mirrors os.path.splitext(filename)[0].
func pythonSplitextBase(filename string) string {
	dot := strings.LastIndex(filename, ".")
	if dot <= 0 {
		return filename
	}
	return filename[:dot]
}

func sortedRenamed(renamed map[string]string) []string {
	keys := make([]string, 0, len(renamed))
	for key := range renamed {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
