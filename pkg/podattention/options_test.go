// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package podattention_test

import (
	"encoding/json"
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/podattention"
)

// optionsDoc is testdata/options_ttl.json — captured by running the Python's own
// `build_options`, `_validated_expires_at`, `_ask_ttl_seconds` and
// `_expires_at_or_default` before any Go form existed.
//
// ⚠️ The Python's `datetime.now` was patched to the fixture's `fixed_now`, so the
// default-deadline arm is compared against a real Python output rather than a
// hand-computed expectation.
type optionsDoc struct {
	FixedNow           string  `json:"fixed_now"`
	DefaultAskTTLHours float64 `json:"default_ask_ttl_hours"`
	BuildOptions       []struct {
		Label       string   `json:"label"`
		Labels      []string `json:"labels"`
		Recommended string   `json:"recommended"`
		Expected    struct {
			OK    bool                  `json:"ok"`
			Value []podattention.Option `json:"value"`
			Error string                `json:"error"`
		} `json:"expected"`
	} `json:"build_options"`
	ValidatedExpiresAt []struct {
		Label    string `json:"label"`
		Raw      string `json:"raw"`
		Expected struct {
			OK    bool   `json:"ok"`
			Value string `json:"value"`
			Error string `json:"error"`
		} `json:"expected"`
	} `json:"validated_expires_at"`
	AskTTLSeconds []struct {
		Label    string `json:"label"`
		Env      string `json:"env"`
		Expected struct {
			OK    bool    `json:"ok"`
			Value float64 `json:"value"`
			Error string  `json:"error"`
		} `json:"expected"`
	} `json:"ask_ttl_seconds"`
	ExpiresAtOrDefault []struct {
		Label    string  `json:"label"`
		Raw      string  `json:"raw"`
		Seconds  float64 `json:"seconds"`
		Expected struct {
			OK    bool   `json:"ok"`
			Value string `json:"value"`
			Error string `json:"error"`
		} `json:"expected"`
	} `json:"expires_at_or_default"`
}

func loadOptionsDoc() optionsDoc {
	raw, err := os.ReadFile("testdata/options_ttl.json")
	Expect(err).To(BeNil())
	var doc optionsDoc
	Expect(json.Unmarshal(raw, &doc)).To(BeNil())
	return doc
}

var _ = Describe("pod-attention options and TTL parity", func() {
	It("carries the Python's default ask TTL", func() {
		Expect(podattention.DefaultAskTTLHours).To(Equal(loadOptionsDoc().DefaultAskTTLHours))
	})

	It("agrees on build_options for every captured case", func() {
		cases := loadOptionsDoc().BuildOptions
		Expect(cases).NotTo(BeEmpty())
		for _, c := range cases {
			got, err := podattention.BuildOptions(c.Labels, c.Recommended)
			if c.Expected.OK {
				Expect(err).To(BeNil(), c.Label)
				Expect(got).To(Equal(c.Expected.Value), c.Label)
				continue
			}
			Expect(err).NotTo(BeNil(), c.Label)
			Expect(err.Error()).To(Equal(c.Expected.Error), c.Label)
		}
	})

	It("agrees on validated_expires_at for every captured case", func() {
		doc := loadOptionsDoc()
		now, err := time.Parse(time.RFC3339, doc.FixedNow)
		Expect(err).To(BeNil())
		Expect(doc.ValidatedExpiresAt).NotTo(BeEmpty())
		for _, c := range doc.ValidatedExpiresAt {
			got, err := podattention.ValidateExpiresAt(c.Raw, now)
			if c.Expected.OK {
				Expect(err).To(BeNil(), c.Label)
				Expect(got).To(Equal(c.Expected.Value), c.Label)
				continue
			}
			Expect(err).NotTo(BeNil(), c.Label)
			Expect(err.Error()).To(Equal(c.Expected.Error), c.Label)
		}
	})

	It("agrees on ask_ttl_seconds for every captured case", func() {
		cases := loadOptionsDoc().AskTTLSeconds
		Expect(cases).NotTo(BeEmpty())
		// The fixture must discriminate: the error and the value arms both appear.
		okCount, errCount := 0, 0
		for _, c := range cases {
			if c.Expected.OK {
				okCount++
			} else {
				errCount++
			}
		}
		Expect(okCount).To(BeNumerically(">=", 3), "the fixture needs value arms")
		Expect(errCount).To(BeNumerically(">=", 3), "the fixture needs refusal arms")
		for _, c := range cases {
			got, err := podattention.AskTTLSeconds(c.Env)
			if c.Expected.OK {
				Expect(err).To(BeNil(), c.Label)
				Expect(got).To(Equal(c.Expected.Value), c.Label)
				continue
			}
			Expect(err).NotTo(BeNil(), c.Label)
			Expect(err.Error()).To(Equal(c.Expected.Error), c.Label)
		}
	})

	It("agrees on expires_at_or_default, including Python's isoformat spelling", func() {
		doc := loadOptionsDoc()
		now, err := time.Parse(time.RFC3339, doc.FixedNow)
		Expect(err).To(BeNil())
		Expect(doc.ExpiresAtOrDefault).NotTo(BeEmpty())
		for _, c := range doc.ExpiresAtOrDefault {
			got, err := podattention.ExpiresAtOrDefault(c.Raw, c.Seconds, now)
			if c.Expected.OK {
				Expect(err).To(BeNil(), c.Label)
				// ⚠️ Compared as a STRING: the default arm's spelling is Python's
				// isoformat (`+00:00`, and `.500000` rather than Go's `.5`), and the
				// store's parser accepts both — but the fixture pins what the Python sent.
				Expect(got).To(Equal(c.Expected.Value), c.Label)
				continue
			}
			Expect(err).NotTo(BeNil(), c.Label)
			Expect(err.Error()).To(Equal(c.Expected.Error), c.Label)
		}
	})
})
