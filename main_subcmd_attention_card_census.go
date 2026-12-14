// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/cardcensus"
)

// `claude-wrapper attention-card-census` — classify every attention card in a window.
//
// ⚠️ The `.py` stays until the SC2 diff and the three SC3 probes are quoted.

func init() {
	registerSubcommand("attention-card-census", func(argv []string) int {
		return cardcensus.Main(argv, cardCensusDeps())
	})
}

// cardCensusDeps wires the entry point to the real store and disk.
func cardCensusDeps() cardcensus.MainDeps {
	home, _ := os.UserHomeDir()
	outDir := filepath.Join(home, ".claude", "state", "attention-census")
	return cardcensus.MainDeps{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Exists: func(path string) bool {
			_, err := os.Stat(path)
			return err == nil
		},
		ReadRecord: func(sid string) (map[string]any, bool) {
			raw, err := os.ReadFile(filepath.Join(home, ".claude", "state", "spawn-ledger", sid+".json"))
			if err != nil {
				return nil, false
			}
			var record map[string]any
			if json.Unmarshal(raw, &record) != nil {
				return nil, false
			}
			return record, true
		},
		Fetch: func(limit, offset int) ([]map[string]any, error) {
			url := fmt.Sprintf("%s/api/1.0/attention/history?limit=%d&offset=%d",
				os.Getenv("ATTENTION_STORE"), limit, offset)
			client := &http.Client{Timeout: 10 * time.Second}
			resp, err := client.Get(url)
			if err != nil {
				return nil, err
			}
			defer func() { _ = resp.Body.Close() }()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				return nil, err
			}
			var payload any
			if err := json.Unmarshal(body, &payload); err != nil {
				return nil, err
			}
			return cardcensus.ItemsOf(payload), nil
		},
		WriteCSV: func(name string, rows [][]string) error {
			if err := os.MkdirAll(outDir, 0o755); err != nil {
				return err
			}
			handle, err := os.Create(filepath.Join(outDir, name))
			if err != nil {
				return err
			}
			defer func() { _ = handle.Close() }()
			writer := csv.NewWriter(handle)
			if err := writer.WriteAll(rows); err != nil {
				return err
			}
			writer.Flush()
			return writer.Error()
		},
		WriteMarkdown: func(name, body string) error {
			if err := os.MkdirAll(outDir, 0o755); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(outDir, name),
				[]byte(strings.TrimSuffix(body, "\n")+"\n"), 0o644)
		},
	}
}
