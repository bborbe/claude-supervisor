// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package jumplink_test

import (
	"bytes"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/jumplink"
)

func TestJumpLink(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "jumplink suite")
}

func deps(env map[string]string, token string, title string, hasTitle bool) jumplink.Deps {
	return jumplink.Deps{
		Getenv: func(key string) string { return env[key] },
		ReadFile: func(path string) (string, error) {
			if token == "" {
				return "", &notFoundError{}
			}
			return token, nil
		},
		PaneTitle: func(string) (string, bool) { return title, hasTitle },
		HomeDir:   func() (string, error) { return "/home/op", nil },
	}
}

type notFoundError struct{}

func (*notFoundError) Error() string { return "not found" }

var _ = Describe("jumplink", func() {
	Describe("Render", func() {
		It("falls back to /supervisor:jump when no token is readable", func() {
			Expect(jumplink.Render(deps(nil, "", "", false), "42", false)).
				To(Equal("/supervisor:jump 42"))
		})

		It("emits the URL with the default host and port", func() {
			Expect(jumplink.Render(deps(nil, "tok\n", "", false), "42", false)).
				To(Equal("http://127.0.0.1:1337/jump?pane=42&t=tok"))
		})

		It("honours JUMP_HOST and JUMP_PORT and encodes the token", func() {
			env := map[string]string{"JUMP_HOST": "jump.local", "JUMP_PORT": "8080"}
			Expect(jumplink.Render(deps(env, "a&b #c", "", false), "7", false)).
				To(Equal("http://jump.local:8080/jump?pane=7&t=a%26b+%23c"))
		})

		It("discards a malformed host or out-of-range port for the defaults", func() {
			env := map[string]string{"JUMP_HOST": "http://bad/x", "JUMP_PORT": "70000"}
			Expect(jumplink.Render(deps(env, "tok", "", false), "7", false)).
				To(Equal("http://127.0.0.1:1337/jump?pane=7&t=tok"))
			env = map[string]string{"JUMP_PORT": "0"}
			Expect(jumplink.Render(deps(env, "tok", "", false), "7", false)).
				To(Equal("http://127.0.0.1:1337/jump?pane=7&t=tok"))
		})

		It("reads JUMP_TOKEN_PATH instead of the default", func() {
			env := map[string]string{"JUMP_TOKEN_PATH": "/custom/token"}
			var readPath string
			d := deps(env, "tok", "", false)
			d.ReadFile = func(path string) (string, error) {
				readPath = path
				return "tok", nil
			}
			Expect(jumplink.Render(d, "7", false)).To(ContainSubstring("t=tok"))
			Expect(readPath).To(Equal("/custom/token"))
		})

		It("prefixes the pane title when --label is set", func() {
			Expect(jumplink.Render(deps(nil, "tok", "build", true), "7", true)).
				To(Equal("jump: build — http://127.0.0.1:1337/jump?pane=7&t=tok"))
		})

		It("prints just the link when the title cannot be read", func() {
			Expect(jumplink.Render(deps(nil, "tok", "", false), "7", true)).
				To(Equal("jump: http://127.0.0.1:1337/jump?pane=7&t=tok"))
		})

		It("turns an empty title into (untitled)", func() {
			Expect(jumplink.Render(deps(nil, "tok", "(untitled)", true), "7", true)).
				To(Equal("jump: (untitled) — http://127.0.0.1:1337/jump?pane=7&t=tok"))
		})
	})

	Describe("CleanTitle", func() {
		It("strips a leading status glyph and trims", func() {
			Expect(jumplink.CleanTitle("✳ build")).To(Equal("build"))
			Expect(jumplink.CleanTitle("  ● task  ")).To(Equal("task"))
		})

		It("turns an empty or glyph-only title into (untitled)", func() {
			Expect(jumplink.CleanTitle("")).To(Equal("(untitled)"))
			Expect(jumplink.CleanTitle("  ")).To(Equal("(untitled)"))
			Expect(jumplink.CleanTitle("✳")).To(Equal("(untitled)"))
		})

		It("leaves a plain title untouched", func() {
			Expect(jumplink.CleanTitle("plain title")).To(Equal("plain title"))
		})
	})

	Describe("Main", func() {
		It("returns 2 and the usage line on the wrong argument count", func() {
			var out, errOut bytes.Buffer
			code := jumplink.Main([]string{"--label"}, &out, &errOut, deps(nil, "", "", false))
			Expect(code).To(Equal(2))
			Expect(errOut.String()).To(Equal("usage: jump-link.py <pane-id> [--label]\n"))
			Expect(out.String()).To(BeEmpty())
		})

		It("returns 2 and refuses a non-integer pane id", func() {
			var out, errOut bytes.Buffer
			code := jumplink.Main([]string{"abc"}, &out, &errOut, deps(nil, "", "", false))
			Expect(code).To(Equal(2))
			Expect(errOut.String()).To(Equal("jump-link: pane id must be an integer\n"))
		})

		It("returns 0 and prints one line for a valid pane id", func() {
			var out, errOut bytes.Buffer
			code := jumplink.Main([]string{"42"}, &out, &errOut, deps(nil, "", "", false))
			Expect(code).To(Equal(0))
			Expect(strings.TrimSpace(out.String())).To(Equal("/supervisor:jump 42"))
		})

		It("accepts --label in any position", func() {
			var out, errOut bytes.Buffer
			code := jumplink.Main([]string{"--label", "42"}, &out, &errOut, deps(nil, "tok", "build", true))
			Expect(code).To(Equal(0))
			Expect(strings.TrimSpace(out.String())).
				To(Equal("jump: build — http://127.0.0.1:1337/jump?pane=42&t=tok"))
		})
	})
})
