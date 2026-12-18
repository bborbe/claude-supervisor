// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestContentKeyIgnoresExcludedFields(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	base := "---\nstatus: in_progress\nphase: execution\nmode: interactive\nclaude_session_id: one\nmetrics_sessions:\n    - session_id: a\nassignee: manager\n---\nbody\n"
	other := "---\nstatus: in_progress\nphase: execution\nmode: headless\nclaude_session_id: two\nmetrics_sessions:\n    - session_id: b\n    - session_id: c\nassignee: manager\n---\nbody\n"
	changed := "---\nstatus: completed\nphase: execution\nmode: interactive\nclaude_session_id: one\nmetrics_sessions:\n    - session_id: a\nassignee: manager\n---\nbody\n"
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	keyBase, err := contentKey(ctx, write("base.md", base))
	if err != nil {
		t.Fatal(err)
	}
	keyOther, err := contentKey(ctx, write("other.md", other))
	if err != nil {
		t.Fatal(err)
	}
	keyChanged, err := contentKey(ctx, write("changed.md", changed))
	if err != nil {
		t.Fatal(err)
	}
	if keyBase != keyOther {
		t.Fatalf("excluded fields must not move the key: %s vs %s", keyBase, keyOther)
	}
	if keyBase == keyChanged {
		t.Fatal("status must move the key")
	}
}

func TestDeclaredMembersKeepsH3InsideGoals(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Topic.md")
	content := "---\npage_type: topic\n---\n\n## Goals\n\n- [[Goal One]]\n### Phase 1\n- [[Goal Two]]\n## Other\n- [[Not A Member]]\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	members, err := declaredMembers(path)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(members, ",")
	if got != "Goal One,Goal Two" {
		t.Fatalf("members = %q", got)
	}
}

func TestClassifyDivergenceArms(t *testing.T) {
	set := func(values ...string) map[string]bool {
		out := map[string]bool{}
		for _, value := range values {
			out[value] = true
		}
		return out
	}
	cases := []struct {
		name         string
		mine, gate   map[string]bool
		members      []string
		membersKnown bool
		want         string
	}{
		{"unclassified", set("A"), set("B"), nil, false, "unclassified"},
		{"healthy", set("A", "B"), set("A"), []string{"A", "B"}, true, "healthy"},
		{"caller-format", set("A"), set("B"), []string{"A"}, true, "caller-format"},
		{"caller-scan-suspect", set("A"), set("A", "B"), []string{"A", "B"}, true, "caller-scan-suspect"},
		{"caller-overshoot", set("A", "X"), set("A"), []string{"A"}, true, "caller-overshoot"},
		{"both-sides-moved", set("A", "X"), set("A", "B"), []string{"A"}, true, "both-sides-moved"},
	}
	for _, tc := range cases {
		kind, sentence := classifyDivergence(tc.mine, tc.gate, tc.members, tc.membersKnown)
		if kind != tc.want || sentence == "" {
			t.Fatalf("%s: kind=%q sentence=%q", tc.name, kind, sentence)
		}
	}
}

func TestTrackedNameNormalisesToBareStem(t *testing.T) {
	cases := map[string]string{
		"Alpha Task":             "Alpha Task",
		"Alpha Task.md":          "Alpha Task",
		"25 Tasks/Alpha Task.md": "Alpha Task",
		"  beta.md  ":            "beta",
		".md":                    "",
		"Alpha Task.MD":          "Alpha Task",
	}
	for input, want := range cases {
		if got := trackedName(input); got != want {
			t.Fatalf("trackedName(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestPayloadSharesTrackedName(t *testing.T) {
	long := "A Very Long Task Name That Exceeds Twenty Characters"
	if !payloadSharesTrackedName("│ A Very Long Task Nam… │", []string{long}) {
		t.Fatal("a 20-char prefix must match")
	}
	if payloadSharesTrackedName("│ Other │", []string{"Alpha Task"}) {
		t.Fatal("an unrelated table must not match")
	}
	if payloadSharesTrackedName("", []string{"Alpha Task"}) {
		t.Fatal("an empty table must not match")
	}
	if !payloadSharesTrackedName("\x1b]8;;https://x\x1b\\Alpha Task\x1b]8;;\x1b\\", []string{"Alpha Task"}) {
		t.Fatal("OSC 8 wrappers must not hide a name")
	}
}

func TestVaultRootErrorShapes(t *testing.T) {
	if got := vaultRootError("relative"); !strings.Contains(got, "--vault must be an absolute path") {
		t.Fatalf("relative: %q", got)
	}
	dir := t.TempDir()
	if got := vaultRootError(filepath.Join(dir, "missing")); !strings.Contains(got, "--vault is not a directory") {
		t.Fatalf("missing: %q", got)
	}
	if got := vaultRootError(dir); !strings.Contains(got, "--vault is not a vault root") {
		t.Fatalf("plain dir: %q", got)
	}
	if err := os.MkdirAll(filepath.Join(dir, "24 Goals"), 0o750); err != nil {
		t.Fatal(err)
	}
	if got := vaultRootError(dir); got != "" {
		t.Fatalf("valid root: %q", got)
	}
}

func TestResolveSubjectShapes(t *testing.T) {
	ctx := context.Background()
	vault := t.TempDir()
	if err := os.MkdirAll(filepath.Join(vault, "24 Goals"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(vault, "23 Topics"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, "24 Goals", "Goal One.md"), []byte("---\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, "23 Topics", "Topic One.md"),
		[]byte("---\npage_type: topic\n---\n## Goals\n- [[Goal One]]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, "23 Topics", "Both.md"),
		[]byte("---\npage_type: topic\n---\n## Goals\n- [[X]]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, "24 Goals", "Both.md"), []byte("---\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	branch, members, err := resolveSubject(ctx, vault, "Goal One")
	if err != nil || branch != "goal" || len(members) != 1 || members[0] != "Goal One" {
		t.Fatalf("goal: %q %v %v", branch, members, err)
	}
	branch, members, err = resolveSubject(ctx, vault, "Topic One")
	if err != nil || branch != "topic" || len(members) != 1 || members[0] != "Goal One" {
		t.Fatalf("topic: %q %v %v", branch, members, err)
	}
	if _, _, err := resolveSubject(ctx, vault, "Both"); err == nil || !strings.Contains(err.Error(), "ambiguous subject") {
		t.Fatalf("both: %v", err)
	}
	if _, _, err := resolveSubject(ctx, vault, "Missing"); err == nil || !strings.Contains(err.Error(), "no subject page") {
		t.Fatalf("missing: %v", err)
	}
}

func TestPythonJSONStringEscapesNonASCII(t *testing.T) {
	if got := pyJSONString("👤 YOURS"); got != "\"\\ud83d\\udc64 YOURS\"" {
		t.Fatalf("got %q", got)
	}
	if got := pyJSONString("a\"b\\c\n"); got != `"a\"b\\c\n"` {
		t.Fatalf("got %q", got)
	}
	if got := pyRepr("a'b"); got != `"a'b"` {
		t.Fatalf("got %q", got)
	}
}

func TestGateEnvPanesReadsWrapperRoute(t *testing.T) {
	dir := t.TempDir()
	roleMap := filepath.Join(dir, "role-map.json")
	if err := os.WriteFile(roleMap, []byte(`{"Hold":{"window_id":2}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	requested := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested <- r.Method + " " + r.URL.Path
		_, _ = w.Write([]byte(`{"panes":[{"window_id":2,"pane_id":83,"title":"hold"}]}`))
	}))
	defer srv.Close()
	t.Setenv("SUPERVISOR_WRAPPER_URL", srv.URL)
	t.Setenv("SUPERVISOR_ROLE_MAP", roleMap)

	env := newGateEnv(context.Background())
	held := env.inHoldWindow("83")
	if held == nil || !*held {
		t.Fatalf("inHoldWindow(83) = %v, want true", held)
	}
	select {
	case got := <-requested:
		if got != "GET /api/1.0/panes" {
			t.Fatalf("request = %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("no request observed on /api/1.0/panes")
	}
}
