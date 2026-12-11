// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/resolvefolders"
)

func TestMain(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "cmd/resolve-folders suite")
}

// The binary's whole job is to forward argv to the package entry point with
// production deps. main() calls os.Exit, so this exercises the same call it
// makes — which is what a compile-and-wire test can reach without forking.
var _ = ginkgo.Describe("the binary", func() {
	ginkgo.It("forwards probe to the package and prints the producer line", func() {
		var out, errOut strings.Builder
		code := resolvefolders.RunCLI(
			context.Background(),
			resolvefolders.Deps{
				VaultCLI: "vault-cli",
				Timeout:  time.Second,
				Getwd:    os.Getwd,
				Run: func(context.Context, string, ...string) (string, string, int, error) {
					return `[{"name":"v","path":"/v"}]`, "", 0, nil
				},
			},
			[]string{"probe"}, &out, &errOut,
		)

		gomega.Expect(code).To(gomega.Equal(resolvefolders.ExitOK))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("action=resolve-folders result=none"))
	})
})
