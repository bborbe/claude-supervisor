// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPaneListAndPaneText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		switch r.URL.Path {
		case "/api/1.0/panes":
			_, _ = w.Write([]byte(`{"panes":[{"pane_id":11,"title":"t","tty_name":"/dev/ttys008"}]}`))
		case "/api/1.0/panes/11/text":
			_, _ = w.Write([]byte(`{"text":"hello"}`))
		default:
			http.Error(w, "no such pane", http.StatusNotFound)
		}
	}))
	defer srv.Close()
	t.Setenv("SUPERVISOR_WRAPPER_URL", srv.URL)

	var out, errOut bytes.Buffer
	if code := runPaneList(nil, &out, &errOut); code != 0 {
		t.Fatalf("pane-list exit %d: %s", code, errOut.String())
	}
	var envelope struct {
		Panes []struct {
			PaneID int `json:"pane_id"`
		} `json:"panes"`
	}
	if err := json.Unmarshal(out.Bytes(), &envelope); err != nil {
		t.Fatalf("pane-list output is not JSON: %v", err)
	}
	if len(envelope.Panes) != 1 || envelope.Panes[0].PaneID != 11 {
		t.Fatalf("pane-list output: %s", out.String())
	}

	out.Reset()
	errOut.Reset()
	if code := runPaneText([]string{"--pane-id", "11"}, &out, &errOut); code != 0 {
		t.Fatalf("pane-text exit %d: %s", code, errOut.String())
	}
	if out.String() != "hello" {
		t.Fatalf("pane-text output %q, want %q", out.String(), "hello")
	}

	out.Reset()
	errOut.Reset()
	if code := runPaneText([]string{"--pane-id", "99"}, &out, &errOut); code == 0 {
		t.Fatalf("pane-text on a missing pane exited 0")
	}
	if code := runPaneText(nil, &out, &errOut); code != 2 {
		t.Fatalf("pane-text without --pane-id exit %d, want 2", code)
	}
	if code := runPaneText([]string{"--pane-id", "abc"}, &out, &errOut); code != 2 {
		t.Fatalf("pane-text with a non-integer pane id exit %d, want 2", code)
	}
}

func TestPaneTextForwardsEscapes(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"text":"hi"}`))
	}))
	defer srv.Close()
	t.Setenv("SUPERVISOR_WRAPPER_URL", srv.URL)

	var out, errOut bytes.Buffer
	if code := runPaneText([]string{"--pane-id", "11", "--escapes"}, &out, &errOut); code != 0 {
		t.Fatalf("pane-text --escapes exit %d: %s", code, errOut.String())
	}
	if gotQuery != "escapes=1" {
		t.Fatalf("escapes query %q, want %q", gotQuery, "escapes=1")
	}
}

func TestPaneReadSubcommandsRegistered(t *testing.T) {
	for _, name := range []string{"pane-list", "pane-text"} {
		if _, ok := subcommands[name]; !ok {
			t.Fatalf("subcommand %q is not registered", name)
		}
	}
}

func TestPaneListFailureExitsNonZero(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "list failed", http.StatusInternalServerError)
	}))
	defer srv.Close()
	t.Setenv("SUPERVISOR_WRAPPER_URL", srv.URL)

	var out, errOut bytes.Buffer
	if code := runPaneList(nil, &out, &errOut); code != 1 {
		t.Fatalf("pane-list on a 500 exit %d, want 1", code)
	}
	if errOut.Len() == 0 {
		t.Fatalf("pane-list on a 500 printed no error")
	}
}

func TestPaneTextSocketReadsDtachSession(t *testing.T) {
	var gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"text":"MARKER-abc"}`))
	}))
	defer srv.Close()
	t.Setenv("SUPERVISOR_WRAPPER_URL", srv.URL)

	var out, errOut bytes.Buffer
	if code := runPaneText([]string{"--socket", "/tmp/cc-detach-501/cc-190.sock"}, &out, &errOut); code != 0 {
		t.Fatalf("pane-text --socket exit %d: %s", code, errOut.String())
	}
	if out.String() != "MARKER-abc" {
		t.Fatalf("pane-text --socket output %q", out.String())
	}
	if gotPath != "/api/1.0/dtach/text" ||
		gotQuery != "socket=%2Ftmp%2Fcc-detach-501%2Fcc-190.sock" {
		t.Fatalf("request path %q query %q", gotPath, gotQuery)
	}
}
