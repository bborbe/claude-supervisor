// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// storeReadTimeout bounds one attention-store read.
const storeReadTimeout = 10 * time.Second

// NewHTTPStoreGetter reads the attention store over HTTP.
//
// It returns `(nil, nil)` for a 404 — "the store answered, the record is absent" —
// and an error for anything else, because the gate check must be able to tell
// "nothing is there" from "I could not ask". A non-200 that is not a 404 is the
// latter.
func NewHTTPStoreGetter(baseURL string, client *http.Client) StoreGetter {
	base := strings.TrimRight(baseURL, "/")
	if client == nil {
		client = &http.Client{Timeout: storeReadTimeout}
	}
	return func(path string) (any, error) {
		response, err := client.Get(base + path) //nolint:gosec // the store URL is operator configuration
		if err != nil {
			return nil, err
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode == http.StatusNotFound {
			return nil, nil
		}
		if response.StatusCode != http.StatusOK {
			return nil, &storeStatusError{status: response.StatusCode, path: path}
		}
		raw, err := io.ReadAll(response.Body)
		if err != nil {
			return nil, err
		}
		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		return value, nil
	}
}

// storeStatusError is a non-200, non-404 answer.
type storeStatusError struct {
	status int
	path   string
}

func (e *storeStatusError) Error() string {
	return "attention store returned " + http.StatusText(e.status) + " for " + e.path
}

// NewEnvCloseDeps builds the close path's dependencies from the process
// environment and the daemon's own pane plumbing.
//
// It lives here, not in `pkg`, because `managerfleet` imports `pkg` and the
// reverse would be a cycle — the same constraint that shaped the lister adapter.
//
// The lister and the anchor are the SAME readers `cmd/close-worker` wires, so the
// daemon and the standalone binary run one definition of each.
//
// vaultAPIURL is REQUIRED: the anchor reads every vault's row index through it, and
// a client built with an empty base URL fails every read — which the close path
// reports as `task-unresolved` for every target, i.e. a closer that can never
// close anything. An empty value falls back to pkg.DefaultVaultAPIURL.
func NewEnvCloseDeps(
	vaultAPIURL string,
	joiner pkg.PaneJoiner,
	tabs pkg.TabClient,
	now libtime.CurrentDateTimeGetter,
) CloseDeps {
	if strings.TrimSpace(vaultAPIURL) == "" {
		vaultAPIURL = pkg.DefaultVaultAPIURL
	}
	storeBase := pkg.SpawnLedgerEndpointBase(strings.TrimSpace(os.Getenv("ATTENTION_STORE_URL")))
	return CloseDeps{
		RegistryDir:   os.Getenv("SUPERVISOR_SESSIONS_DIR"),
		HoldStore:     envPathDefault("SUPERVISOR_SESSION_HOLDS", holdStorePath()),
		ProjectsDir:   envPath("PROJECTS_DIR", ".claude/projects"),
		SelfSessionID: os.Getenv("CLAUDE_CODE_SESSION_ID"),
		Store:         NewHTTPStoreGetter(storeBase, nil),
		Anchor:        &VaultAnchor{Client: pkg.VaultAPIClientFromEnv(vaultAPIURL)},
		Lister:        pkg.NewEnvLiveWorkerLister(),
		Marker:        pkg.NewStanddownMarkerWriter(),
		WorkerManagerDir: envPath(
			"WORKER_MANAGER_STATE_DIR", ".claude/state/worker-manager",
		),
		Pane: NewPane(joiner, tabs, now),
	}
}

// envPath reads one path from the environment, falling back to the same default
// `close-worker.py` uses — relative to the home directory.
//
// The fallback is load-bearing: an UNSET hold store must mean the operator's real
// store, not "nothing is held". A closer that read an empty path would skip the
// `held-session` guard entirely, which is the fail-open direction on the one
// refusal that exists to protect the operator's own park.
// holdStorePath is the hold store's default, honouring `XDG_STATE_HOME` exactly as the
// writer (`pkg/sessionholds`) does — a divergence here fails the closer's held-session
// guard open, and this is the only closer left.
func holdStorePath() string {
	var current string
	if base := os.Getenv("XDG_STATE_HOME"); base != "" {
		current = filepath.Join(base, "claude-supervisor", "session-holds.json")
	} else if home, err := os.UserHomeDir(); err != nil {
		return filepath.Join("~", ".local", "state", "claude-supervisor", "session-holds.json")
	} else {
		current = filepath.Join(home, ".local", "state", "claude-supervisor", "session-holds.json")
	}
	if _, err := os.Stat(current); err == nil {
		return current
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return current
	}
	legacy := filepath.Join(home, ".claude", "state", "session-holds.json")
	if _, err := os.Stat(legacy); err == nil {
		return legacy
	}
	return current
}

// envPathDefault is envPath with an already-resolved default.
func envPathDefault(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func envPath(name, homeRelative string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, homeRelative)
}
