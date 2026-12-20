// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package whoneedsmyhelp

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// Config carries every root and tunable the sweep reads, resolved once at Run.
//
// The Python reads these at import time; resolving them at Run keeps the package
// testable and lets a parity replay point the whole sweep at a fixture tree.
type Config struct {
	Home                string
	StateDir            string
	ObsidianRoot        string
	SessionsDir         string
	ProjectsDir         string
	StoreURL            string
	StoreTimeout        time.Duration
	WatcherDir          string
	LegacyWatcherDir    string
	CauseStateDir       string
	LegacyCauseStateDir string
	PersonalVault       string
	WorkerManagerDir    string
	PostedCloserTTL     float64
	SessionID           string
	Now                 func() time.Time
	// VaultAPI answers the vault-api task projection the anchored-task status
	// lookup reads. nil (a test that does not exercise the lookup) answers no
	// rows, which reads as "unresolvable" and keeps the gate open.
	VaultAPI pkg.VaultAPIClient
}

// ConfigFromEnv resolves the config the way the Python resolves its module
// constants: environment first, then the HOME-relative default.
func ConfigFromEnv() Config {
	home := os.Getenv("HOME")
	if home == "" {
		if resolved, err := os.UserHomeDir(); err == nil {
			home = resolved
		}
	}
	storeURL := "http://localhost:18080"
	if value, ok := os.LookupEnv("ATTENTION_STORE_URL"); ok {
		storeURL = value
	}
	watcherDir := statehome.ServiceStateDir("attention-watcher")
	if watcherDir == "" {
		watcherDir = filepath.Join(home, ".local", "state", "claude-supervisor", "attention-watcher")
	}
	legacyWatcherDir := filepath.Join(home, ".claude", "state", "attention-watcher")
	if value := os.Getenv("ATTENTION_WATCHER_DIR"); value != "" {
		watcherDir = value
		legacyWatcherDir = ""
	}
	causeDir := statehome.ServiceStateDir("who-needs-me")
	if causeDir == "" {
		causeDir = filepath.Join(home, ".local", "state", "claude-supervisor", "who-needs-me")
	}
	legacyCauseDir := filepath.Join(home, ".claude", "state", "who-needs-me")
	if value := os.Getenv("WHO_NEEDS_ME_STATE_DIR"); value != "" {
		causeDir = value
		legacyCauseDir = ""
	}
	return Config{
		Home:                home,
		StateDir:            envOr("ATTENTION_STATE_DIR", filepath.Join(home, ".claude", "state", "attention")),
		ObsidianRoot:        filepath.Join(home, "Documents", "Obsidian"),
		SessionsDir:         envOr("SESSIONS_DIR", filepath.Join(home, ".claude", "sessions")),
		ProjectsDir:         envOr("PROJECTS_DIR", filepath.Join(home, ".claude", "projects")),
		StoreURL:            strings.TrimRight(storeURL, "/"),
		StoreTimeout:        time.Duration(envFloat("ATTENTION_STORE_TIMEOUT", 3) * float64(time.Second)),
		WatcherDir:          watcherDir,
		LegacyWatcherDir:    legacyWatcherDir,
		CauseStateDir:       causeDir,
		LegacyCauseStateDir: legacyCauseDir,
		PersonalVault:       filepath.Join(home, "Documents", "Obsidian", "private-personal"),
		WorkerManagerDir:    filepath.Join(home, ".claude", "state", "worker-manager"),
		PostedCloserTTL:     postedCloserTTLFromEnv(),
		SessionID:           os.Getenv("CLAUDE_CODE_SESSION_ID"),
		Now:                 time.Now,
		VaultAPI:            pkg.VaultAPIClientFromEnv(vaultAPIURLFromEnv()),
	}
}

// vaultAPIURLFromEnv resolves the vault-api root the way cmd/close-worker does:
// VAULT_API_URL overrides the local index's default.
func vaultAPIURLFromEnv() string {
	if value := strings.TrimSpace(os.Getenv("VAULT_API_URL")); value != "" {
		return value
	}
	return pkg.DefaultVaultAPIURL
}

// envOr returns the environment value when set and non-empty, else fallback.
func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// envFloat parses a float environment value, falling back on an absent or
// unparseable value.
func envFloat(key string, fallback float64) float64 {
	raw, ok := os.LookupEnv(key)
	if !ok {
		return fallback
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return fallback
	}
	return value
}

// postedCloserTTLFromEnv mirrors the Python's guarded TTL reader: only a finite
// positive window is a window; anything else falls back to six hours.
func postedCloserTTLFromEnv() float64 {
	const fallback = 6 * 3600
	raw := os.Getenv("ATTENTION_POSTED_CLOSER_TTL")
	if raw == "" {
		return fallback
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return fallback
	}
	if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
		return fallback
	}
	return value
}

// now returns the configured clock's current time.
func (c Config) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}
