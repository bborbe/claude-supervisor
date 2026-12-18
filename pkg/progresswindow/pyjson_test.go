// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package progresswindow

import (
	"encoding/json"
	"math"
	"os"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("pyjson", func() {
	ginkgo.It("escapes strings like Python json.dumps", func() {
		cases := []struct {
			in          string
			ensureASCII string
			raw         string
		}{
			{"\x00", `"\u0000"`, `"\u0000"`},
			{"\x07", `"\u0007"`, `"\u0007"`},
			{"\b\t\n\f\r", `"\b\t\n\f\r"`, `"\b\t\n\f\r"`},
			{"\x0b", `"\u000b"`, `"\u000b"`},
			{"\x1f", `"\u001f"`, `"\u001f"`},
			{"\x7f", `"\u007f"`, "\"\x7f\""},
			{"é", `"\u00e9"`, `"é"`},
			{"€", `"\u20ac"`, `"€"`},
			{"😀", `"\ud83d\ude00"`, `"😀"`},
			{" ", `"\u2028"`, "\"\u2028\""},
			{"/", `"/"`, `"/"`},
			{"\"", `"\""`, `"\""`},
			{"\\", `"\\"`, `"\\"`},
		}
		for _, tc := range cases {
			gomega.Expect(pyString(tc.in, true)).To(gomega.Equal(tc.ensureASCII))
			gomega.Expect(pyString(tc.in, false)).To(gomega.Equal(tc.raw))
		}
	})

	ginkgo.It("formats floats like CPython repr", func() {
		one, two := 0.1, 0.2
		cases := []struct {
			in   float64
			want string
		}{
			{0.0, "0.0"},
			{1.0, "1.0"},
			{-1.0, "-1.0"},
			{1.5, "1.5"},
			{100.0, "100.0"},
			{1e15, "1000000000000000.0"},
			{1e16, "1e+16"},
			{1e20, "1e+20"},
			{1e-4, "0.0001"},
			{1e-5, "1e-05"},
			{one + two, "0.30000000000000004"},
			{1.0 / 3.0, "0.3333333333333333"},
			{1234567890123456.8, "1234567890123456.8"},
			{123456789012345.0, "123456789012345.0"},
			{1.7976931348623157e308, "1.7976931348623157e+308"},
			{5e-324, "5e-324"},
			{math.Copysign(0, -1), "-0.0"},
		}
		for _, tc := range cases {
			gomega.Expect(pyFloat(tc.in)).To(gomega.Equal(tc.want))
		}
	})

	ginkgo.It("normalizes numbers like Python", func() {
		cases := []struct {
			in   string
			want string
		}{
			{"1e3", "1000.0"},
			{"1.0", "1.0"},
			{"1E3", "1000.0"},
			{"1.50", "1.5"},
			{"1e-5", "1e-05"},
			{"-0", "0"},
			{"0.0", "0.0"},
			{"10000000000000000000000000000000000000000", "10000000000000000000000000000000000000000"},
		}
		for _, tc := range cases {
			gomega.Expect(pyNumber(json.Number(tc.in))).To(gomega.Equal(tc.want))
		}
	})

	ginkgo.It("encodes and decodes through the entry points", func() {
		decoded, ok := DecodeJSON(`{"b":1,"a":[1e3,true,null],"b":2}`)
		gomega.Expect(ok).To(gomega.BeTrue())
		object, ok := decoded.(*JSONObject)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(object.Keys).To(gomega.Equal([]string{"b", "a"}))
		gomega.Expect(PyJSON(object, false, true)).To(gomega.Equal(`{"b": 2, "a": [1000.0, true, null]}`))
		gomega.Expect(PyJSON(object, true, true)).To(gomega.Equal(`{"a": [1000.0, true, null], "b": 2}`))
		gomega.Expect(PyJSONIndent(object, true, true)).To(gomega.Equal("{\n  \"a\": [\n    1000.0,\n    true,\n    null\n  ],\n  \"b\": 2\n}"))
		gomega.Expect(PyJSON(map[string]any{"k": "\U0001f600"}, true, true)).To(gomega.Equal(`{"k": "\ud83d\ude00"}`))
		_, ok = DecodeJSON(`{"a":`)
		gomega.Expect(ok).To(gomega.BeFalse())
		_, ok = DecodeJSON(`{} trailing`)
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("applies the SHA lookahead", func() {
		tokens := findSHATokens("abc1234 deadbeef 1234567 abcdefg 0123456789abcdef0123")
		gomega.Expect(tokens).To(gomega.Equal([]string{"abc1234", "0123456789abcdef0123"}))
		gomega.Expect(isSHAToken("1234567")).To(gomega.BeFalse())
		gomega.Expect(isSHAToken("abc1234")).To(gomega.BeTrue())
		gomega.Expect(isSHAToken("abc123")).To(gomega.BeFalse())
	})

	ginkgo.It("expands ~ like Python", func() {
		home, err := os.UserHomeDir()
		if err != nil {
			ginkgo.Skip("no home dir")
		}
		gomega.Expect(expandUser("~")).To(gomega.Equal(home))
		gomega.Expect(expandUser("~/x/y")).To(gomega.Equal(home + "/x/y"))
		gomega.Expect(expandUser("relative/path")).To(gomega.Equal("relative/path"))
		gomega.Expect(expandUser("~no-such-user-xyz/x")).To(gomega.Equal("~no-such-user-xyz/x"))
	})
})
