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
}
