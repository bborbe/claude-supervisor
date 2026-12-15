// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/cardcensus"
)

// `claude-wrapper attention-card-census` — classify every attention card in a window.

func init() {
	registerSubcommand("attention-card-census", func(argv []string) int {
		deps, err := cardCensusDeps()
		if err != nil {
			fmt.Fprintf(os.Stderr, "FAILED: %v\n", err)
			return 1
		}
		return cardcensus.Main(argv, deps)
	})
}

// cardCensusDeps wires the entry point to the real store and disk.
func cardCensusDeps() (cardcensus.MainDeps, error) {
	home, _ := os.UserHomeDir()
	store := strings.TrimRight(envDefault("ATTENTION_STORE_URL", "http://localhost:18080"), "/")
	timeoutSeconds, err := envFloat("ATTENTION_STORE_TIMEOUT", 20.0)
	if err != nil {
		return cardcensus.MainDeps{}, err
	}
	pageSize, err := envInt("ATTENTION_CENSUS_PAGE_SIZE", 10000)
	if err != nil {
		return cardcensus.MainDeps{}, err
	}
	maxPages, err := envInt("ATTENTION_CENSUS_MAX_PAGES", 40)
	if err != nil {
		return cardcensus.MainDeps{}, err
	}
	outDir := envDefault("ATTENTION_CENSUS_OUT",
		filepath.Join(home, ".claude", "state", "attention-census"))
	ledgerDir := envDefault("SUPERVISOR_LEDGER_DIR",
		filepath.Join(home, ".local", "state", "claude-supervisor", "sessions"))
	managerDir := envDefault("SUPERVISOR_WORKER_MANAGER_DIR",
		filepath.Join(home, ".claude", "state", "worker-manager"))
	return cardcensus.MainDeps{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		// The path passed in is `<sid>.json`, resolved against the worker-manager
		// registry directory, not the process cwd.
		Exists: func(name string) bool {
			_, err := os.Stat(filepath.Join(managerDir, name))
			return err == nil
		},
		// The spawn ledger lives under SUPERVISOR_LEDGER_DIR, not a spawn-ledger
		// directory under ~/.claude/state.
		ReadRecord: func(sid string) (map[string]any, bool) {
			raw, err := os.ReadFile(filepath.Join(ledgerDir, sid+".json"))
			if err != nil {
				return nil, false
			}
			var record map[string]any
			if json.Unmarshal(raw, &record) != nil {
				return nil, false
			}
			return record, true
		},
		Fetch: func(storeURL string, limit, offset int) ([]map[string]any, error) {
			base := strings.TrimRight(storeURL, "/")
			if base == "" {
				base = store
			}
			url := fmt.Sprintf("%s/api/1.0/attention/history?limit=%d&offset=%d",
				base, limit, offset)
			client := &http.Client{Timeout: time.Duration(timeoutSeconds * float64(time.Second))}
			resp, err := client.Get(url)
			if err != nil {
				return nil, err
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				return nil, errors.Errorf(context.Background(), "HTTP %d", resp.StatusCode)
			}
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
		WriteCSV: func(dir string, name string, rows [][]string) error {
			if dir == "" {
				dir = outDir
			}
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return err
			}
			handle, err := os.OpenFile(filepath.Join(dir, name),
				os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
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
		WriteMarkdown: func(dir string, name, body string) error {
			if dir == "" {
				dir = outDir
			}
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(dir, name),
				[]byte(strings.TrimSuffix(body, "\n")+"\n"), 0o600)
		},
		Store:    store,
		Out:      outDir,
		PageSize: pageSize,
		MaxPages: maxPages,
	}, nil
}

// envDefault mirrors Python's os.environ.get(key, fallback): a variable set to the
// empty string is a value, not an absence.
func envDefault(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok {
		return value
	}
	return fallback
}

// envFloat parses a numeric environment override; an unset variable takes fallback
// and an unparseable one fails, as Python's float(os.environ.get(...)) does.
func envFloat(key string, fallback float64) (float64, error) {
	raw, ok := os.LookupEnv(key)
	if !ok {
		return fallback, nil
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, errors.Wrapf(context.Background(), err, "parse %s", key)
	}
	return value, nil
}

// envInt parses an integer environment override; an unset variable takes fallback
// and an unparseable one fails, as Python's int(os.environ.get(...)) does.
func envInt(key string, fallback int) (int, error) {
	raw, ok := os.LookupEnv(key)
	if !ok {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, errors.Wrapf(context.Background(), err, "parse %s", key)
	}
	return value, nil
}
