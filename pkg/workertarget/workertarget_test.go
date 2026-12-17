// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package workertarget_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/workertarget"
)

func TestWorkerTarget(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "workertarget suite")
}

func cfg(env map[string]string, configJSON string) (workertarget.Config, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	merged := map[string]string{}
	for k, v := range env {
		merged[k] = v
	}
	if configJSON != "" {
		path := filepath.Join(GinkgoT().TempDir(), "config.json")
		Expect(os.WriteFile(path, []byte(configJSON), 0o600)).To(Succeed())
		merged["SUPERVISOR_CONFIG"] = path
	} else {
		merged["SUPERVISOR_CONFIG"] = filepath.Join(GinkgoT().TempDir(), "missing.json")
	}
	return workertarget.Config{
		Env:      func(key string) string { return merged[key] },
		HomeDir:  func() (string, error) { return "/home/op", nil },
		ReadFile: os.ReadFile,
		Stdout:   &out,
		Stderr:   &errOut,
	}, &out, &errOut
}

var _ = Describe("workertarget", func() {
	It("prints the default soft target when no config file exists", func() {
		c, out, _ := cfg(nil, "")
		Expect(workertarget.Main(nil, c)).To(Equal(0))
		Expect(out.String()).To(Equal("60\n"))
	})

	It("reports the source with --source", func() {
		c, out, _ := cfg(nil, "")
		Expect(workertarget.Main([]string{"--source"}, c)).To(Equal(0))
		Expect(out.String()).To(Equal("60 default\n"))
	})

	It("lets the environment decide and reports its source", func() {
		c, out, _ := cfg(map[string]string{"SUPERVISOR_MAX_CONCURRENT": "12"}, "")
		Expect(workertarget.Main([]string{"--source"}, c)).To(Equal(0))
		Expect(out.String()).To(Equal("12 env\n"))
	})

	It("prints the hard cap with --hard", func() {
		c, out, _ := cfg(nil, "")
		Expect(workertarget.Main([]string{"--hard", "--source"}, c)).To(Equal(0))
		Expect(out.String()).To(Equal("90 default\n"))
	})

	It("reads the pair from the config file", func() {
		c, out, _ := cfg(nil, `{"spawn":{"maxWorkerSoft":12,"maxWorkerHard":30}}`)
		Expect(workertarget.Main([]string{"--source"}, c)).To(Equal(0))
		Expect(out.String()).To(Equal("12 config\n"))
		c2, out2, _ := cfg(nil, `{"spawn":{"maxWorkerSoft":12,"maxWorkerHard":30}}`)
		Expect(workertarget.Main([]string{"--hard", "--source"}, c2)).To(Equal(0))
		Expect(out2.String()).To(Equal("30 config\n"))
	})

	It("reports unlimited when the soft key is an explicit 0", func() {
		c, out, _ := cfg(nil, `{"spawn":{"maxWorkerSoft":0}}`)
		Expect(workertarget.Main([]string{"--source"}, c)).To(Equal(0))
		Expect(out.String()).To(Equal("unlimited config\n"))
	})

	It("returns 2 and UNKNOWN for an unparseable config, never the default", func() {
		c, out, errOut := cfg(nil, `{not json`)
		Expect(workertarget.Main(nil, c)).To(Equal(2))
		Expect(out.String()).To(BeEmpty())
		Expect(errOut.String()).To(ContainSubstring("UNKNOWN — cannot read"))
	})

	It("returns 2 and UNKNOWN for an invalid value", func() {
		c, out, errOut := cfg(nil, `{"spawn":{"maxWorkerSoft":"many"}}`)
		Expect(workertarget.Main(nil, c)).To(Equal(2))
		Expect(out.String()).To(BeEmpty())
		Expect(errOut.String()).To(ContainSubstring("UNKNOWN — "))
	})

	It("refuses an unknown argument with exit 2", func() {
		c, _, errOut := cfg(nil, "")
		Expect(workertarget.Main([]string{"--bogus"}, c)).To(Equal(2))
		Expect(errOut.String()).To(ContainSubstring("unrecognized arguments"))
	})
})
