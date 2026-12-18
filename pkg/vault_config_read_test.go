// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestReadVaultConfigsSkipsMalformedRows(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vaults.json")
	body := `[{"name":"a","path":"/a"}, null, "bad", {"name":"b","path":123}]`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SUPERVISOR_VAULT_CONFIG", path)
	vaults, ok := ReadVaultConfigs(context.Background())
	if !ok {
		t.Fatal("expected readable config")
	}
	if len(vaults) != 2 || vaults[0].Name != "a" || vaults[1].Path != "123" {
		t.Fatalf("unexpected vaults: %+v", vaults)
	}
}

func TestReadVaultConfigsRefusesNull(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vaults.json")
	if err := os.WriteFile(path, []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SUPERVISOR_VAULT_CONFIG", path)
	if _, ok := ReadVaultConfigs(context.Background()); ok {
		t.Fatal("null config must be unreadable")
	}
}
