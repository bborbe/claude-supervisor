// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// A vault-api client built by hand carries no gateway secret, so against a
// gate-enabled vault-api it answers 401 and the read silently degrades — the
// flagged tick serves no rows and the day-end snapshot loses its subjects.
//
// That is not hypothetical: the first pass migrated five construction sites and
// missed a sixth (main_jobs.go's session-census daily tick), which the reviewer
// caught. A per-call assertion would not have caught it either, because the
// missed call is the one nobody thought to assert on. This is the structural
// guard instead: the struct literal is the tell, and every daemon-side client
// must come from pkg.VaultAPIClientFromEnv, which reads GATEWAY_SECRET once.
var _ = ginkgo.Describe("vault-api client construction", func() {
	ginkgo.It("builds no HTTPVaultAPIClient by hand outside its constructor", func() {
		root, err := os.Getwd()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		var offenders []string
		walkErr := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if info.IsDir() {
				switch info.Name() {
				case ".git", "node_modules", "vendor", "testdata":
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			// vaultapi_client.go is the one legitimate home: the struct and the
			// constructor that fills GatewaySecret.
			if filepath.Base(path) == "vaultapi_client.go" {
				return nil
			}
			body, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			if strings.Contains(string(body), "HTTPVaultAPIClient{") {
				rel, relErr := filepath.Rel(root, path)
				if relErr != nil {
					rel = path
				}
				offenders = append(offenders, rel)
			}
			return nil
		})
		gomega.Expect(walkErr).NotTo(gomega.HaveOccurred())
		gomega.Expect(offenders).To(gomega.BeEmpty(),
			"build the client with pkg.VaultAPIClientFromEnv so it carries GATEWAY_SECRET")
	})
})
