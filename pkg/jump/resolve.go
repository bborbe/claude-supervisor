// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package jump

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// sessionRefRe matches a session id prefix: 6+ hex chars, dashes allowed (a full
// uuid).
var sessionRefRe = regexp.MustCompile(`^[0-9a-fA-F]+$`)

// ResolveNumber is `resolve_number(n, tabs, pmap)`: a bare number resolves to
// `("tab", id)` or `("pane", id)`, or returns an error message when it is
// ambiguous or absent.
//
// A number resolving in only ONE namespace is not ambiguous — jump to it. The
// ambiguity guard is the both-exist-and-disagree case only: refusing a sole pane
// match printed a hint the operator then had to retype, for a collision that did
// not exist.
func ResolveNumber(n int, tabs *Tabs, pmap PaneMap) (string, int, string) {
	tabExists := tabs.Has(n)
	_, paneExists := pmap.Get(strconv.Itoa(n))
	var paneTab *int
	if paneExists {
		p, _ := pmap.Get(strconv.Itoa(n))
		paneTab = p.TabID
	}
	if tabExists && paneExists && (paneTab == nil || *paneTab != n) {
		tab, _ := tabs.Get(n)
		pane, _ := pmap.Get(strconv.Itoa(n))
		return "", 0, fmt.Sprintf(
			"❌ %d is ambiguous — tab %d is %s, but pane %d is %s (tab %s).\n   Use `jump tab:%d` for the tab, or `jump pane:%d` for the pane.",
			n, n, pyRepr(CleanTitle(tab.Title)), n, pyRepr(CleanTitle(pane.Title)), optInt(paneTab), n, n)
	}
	if tabExists {
		return "tab", n, ""
	}
	if paneExists {
		return "pane", n, ""
	}
	return "", 0, fmt.Sprintf("❌ no tab or pane %d.", n)
}

// ResolveName is `resolve_name(name, tabs)`: case-insensitive substring match on
// tab titles. Refuses on 0 or >1.
func ResolveName(name string, tabs *Tabs) (*int, string) {
	needle := strings.ToLower(name)
	hits := make([]int, 0)
	for _, tid := range tabs.IDs() {
		tab, _ := tabs.Get(tid)
		if strings.Contains(strings.ToLower(CleanTitle(tab.Title)), needle) {
			hits = append(hits, tid)
		}
	}
	if len(hits) == 1 {
		return &hits[0], ""
	}
	if len(hits) == 0 {
		return nil, fmt.Sprintf("❌ no tab title matches %s.", pyRepr(name))
	}
	sort.Ints(hits)
	lines := make([]string, 0, len(hits))
	for _, tid := range hits {
		tab, _ := tabs.Get(tid)
		lines = append(lines, fmt.Sprintf("   tab %d  window %s  %s", tid, optInt(tab.WindowID), CleanTitle(tab.Title)))
	}
	return nil, fmt.Sprintf("❌ %d tabs match %s — be more specific:\n%s",
		len(hits), pyRepr(name), strings.Join(lines, "\n"))
}

// LooksLikeSessionRef is `looks_like_session_ref(target)`: true for a sessionId
// prefix — 6+ hex chars, dashes allowed (a full uuid).
func LooksLikeSessionRef(target string) bool {
	bare := strings.ReplaceAll(target, "-", "")
	return len([]rune(bare)) >= 6 && sessionRefRe.MatchString(bare)
}

// ResolveSessionRef is `resolve_session_ref(ref, tabs)`: resolve a sessionId (or
// its prefix) to a tab, via the session record's name.
func ResolveSessionRef(ref string, tabs *Tabs, deps Deps) (*int, string) {
	type hit struct {
		sid  string
		name string
		pid  any
	}
	paths, _ := filepath.Glob(filepath.Join(deps.SessionsDir, "*.json"))
	hits := make([]hit, 0)
	for _, path := range paths {
		raw, err := readFile(path)
		if err != nil {
			continue
		}
		var d map[string]any
		if err := json.Unmarshal(raw, &d); err != nil {
			continue
		}
		sid := ""
		if v, ok := d["sessionId"].(string); ok {
			sid = v
		}
		if !strings.HasPrefix(strings.ToLower(sid), strings.ToLower(ref)) {
			continue
		}
		name := ""
		if v, ok := d["name"].(string); ok {
			name = v
		}
		hits = append(hits, hit{sid: sid, name: name, pid: d["pid"]})
	}
	if len(hits) == 0 {
		return nil, fmt.Sprintf("❌ no session id starts with %s.", pyRepr(ref))
	}
	if len(hits) > 1 {
		lines := make([]string, 0, len(hits))
		for _, h := range hits {
			lines = append(lines, fmt.Sprintf("   %s  pid %s  %s", truncRunes(h.sid, 8), pyStr(h.pid), h.name))
		}
		return nil, fmt.Sprintf("❌ %d sessions match %s — be more specific:\n%s",
			len(hits), pyRepr(ref), strings.Join(lines, "\n"))
	}
	h := hits[0]
	if h.name == "" {
		return nil, fmt.Sprintf("❌ session %s (pid %s) has no name — cannot map it to a tab.", truncRunes(h.sid, 8), pyStr(h.pid))
	}
	tid, errMsg := ResolveName(h.name, tabs)
	if errMsg != "" {
		return nil, fmt.Sprintf("❌ session %s is %s, but %s",
			truncRunes(h.sid, 8), pyRepr(h.name), strings.TrimLeft(errMsg, "❌ "))
	}
	return tid, ""
}

// pyRepr renders a string the way Python's repr does, for the refusal messages.
func pyRepr(text string) string {
	quote := "'"
	if strings.Contains(text, "'") && !strings.Contains(text, `"`) {
		quote = `"`
	}
	var b strings.Builder
	b.WriteString(quote)
	for _, r := range text {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r == rune(quote[0]) {
				b.WriteString(`\`)
			}
			b.WriteRune(r)
		}
	}
	b.WriteString(quote)
	return b.String()
}

// pyStr renders a decoded JSON value the way Python's str() does.
func pyStr(v any) string {
	switch value := v.(type) {
	case nil:
		return "None"
	case string:
		return value
	case bool:
		if value {
			return "True"
		}
		return "False"
	case float64:
		if value == float64(int64(value)) {
			return strconv.FormatInt(int64(value), 10)
		}
		return strconv.FormatFloat(value, 'g', -1, 64)
	default:
		return fmt.Sprint(value)
	}
}
