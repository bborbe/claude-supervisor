// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	stderrors "errors"
	"os"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

// The expected messages below are the exact stdout the Python printed for the captured
// cases in `testdata/attentionaskpost/inputs/fixtures.json`, compared byte-for-byte.
const (
	msgTTLUnparseable = "ATTENTION_ASK_TTL_HOURS='abc' is not a number in (0, 8760]. " +
		"Unset it to use the default (24), or give a value in that range."
	msgExpiresUnparseable = "--expires-at 'not-a-date' is not an RFC3339 timestamp."
	msgExpiresPast        = "--expires-at '2020-01-01T00:00:00Z' is already in the past, " +
		"so the store would remove the card on its first read."
	msgRecommendNotAnOption = "--recommend 'z' is not one of the --option labels"
	msgSubjectPage          = `REFUSED: --subject-page "badformat" is not kind:vault:name`
)

var _ = ginkgo.Describe("PositiveFloatEnv", func() {
	ginkgo.AfterEach(func() {
		gomega.Expect(os.Unsetenv("ATTENTION_ASK_TTL_HOURS")).To(gomega.Succeed())
	})

	ginkgo.It("returns the default when the variable is unset", func() {
		value, err := attentionaskpost.PositiveFloatEnv("ATTENTION_ASK_TTL_HOURS", 24, 8760)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(value).To(gomega.Equal(24.0))
	})

	// ⚠️ Empty is the case the helper exists for: `VAR= cmd` is what an unset shell
	// variable expands to, and it must not be an error.
	ginkgo.It("returns the default when the variable is present but empty", func() {
		gomega.Expect(os.Setenv("ATTENTION_ASK_TTL_HOURS", "")).To(gomega.Succeed())
		value, err := attentionaskpost.PositiveFloatEnv("ATTENTION_ASK_TTL_HOURS", 24, 8760)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(value).To(gomega.Equal(24.0))
	})

	ginkgo.It("returns a valid value", func() {
		gomega.Expect(os.Setenv("ATTENTION_ASK_TTL_HOURS", "48")).To(gomega.Succeed())
		value, err := attentionaskpost.PositiveFloatEnv("ATTENTION_ASK_TTL_HOURS", 24, 8760)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(value).To(gomega.Equal(48.0))
	})

	ginkgo.DescribeTable("refuses a value that is present but unusable",
		func(raw string) {
			gomega.Expect(os.Setenv("ATTENTION_ASK_TTL_HOURS", raw)).To(gomega.Succeed())
			value, err := attentionaskpost.PositiveFloatEnv("ATTENTION_ASK_TTL_HOURS", 24, 8760)
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(value).To(gomega.Equal(0.0))
			var refused attentionaskpost.ConfigRefusedError
			gomega.Expect(stderrors.As(err, &refused)).To(gomega.BeTrue())
			gomega.Expect(refused.Message).To(gomega.ContainSubstring("ATTENTION_ASK_TTL_HOURS='"))
			gomega.Expect(refused.Message).To(gomega.ContainSubstring("is not a number in (0, 8760]"))
		},
		ginkgo.Entry("unparseable", "abc"),
		ginkgo.Entry("zero", "0"),
		ginkgo.Entry("negative", "-1"),
		ginkgo.Entry("nan", "nan"),
		ginkgo.Entry("inf", "inf"),
		ginkgo.Entry("hex float, which Go parses and Python refuses", "0x1p-2"),
		ginkgo.Entry("over the maximum", "9000"),
	)

	ginkgo.It("prints the captured message byte-for-byte", func() {
		gomega.Expect(os.Setenv("ATTENTION_ASK_TTL_HOURS", "abc")).To(gomega.Succeed())
		_, err := attentionaskpost.PositiveFloatEnv("ATTENTION_ASK_TTL_HOURS", 24, 8760)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.Equal(msgTTLUnparseable))
	})
})

var _ = ginkgo.Describe("ValidatedExpiresAt", func() {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

	ginkgo.It("returns a future timestamp unchanged", func() {
		value, err := attentionaskpost.ValidatedExpiresAt("2026-12-15T00:00:00Z", now)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(value).To(gomega.Equal("2026-12-15T00:00:00Z"))
	})

	// ⚠️ Python's fromisoformat accepts these forms and posts them.
	ginkgo.DescribeTable("accepts the ISO forms Python accepts",
		func(raw string) {
			value, err := attentionaskpost.ValidatedExpiresAt(raw, now)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(value).To(gomega.Equal(raw))
		},
		ginkgo.Entry("offset without a colon", "2026-12-15T00:00:00+0000"),
		ginkgo.Entry("space separator", "2026-12-15 00:00:00+00:00"),
		ginkgo.Entry("fractional seconds", "2026-12-15T00:00:00.5Z"),
		ginkgo.Entry("offset without minutes", "2026-12-15T00:00:00+00"),
		ginkgo.Entry("reduced precision with offset", "2026-12-15T12+00:00"),
		ginkgo.Entry("hour-minute with offset", "2026-12-15T12:04+00:00"),
		ginkgo.Entry("basic format with offset", "20261215T000000+0000"),
		ginkgo.Entry("basic hour with offset", "20261215T12+0000"),
		ginkgo.Entry("basic hour-minute with offset", "20261215T1204+0000"),
		ginkgo.Entry("basic full with colon offset", "20261215T120405+00:00"),
		ginkgo.Entry("comma decimal mark", "2026-12-15T00:00:00,5Z"),
	)

	ginkgo.It("refuses an unparseable value with the captured message", func() {
		_, err := attentionaskpost.ValidatedExpiresAt("not-a-date", now)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.Equal(msgExpiresUnparseable))
	})

	// ⚠️ A value carrying a newline must not emit a second output line: the refusal
	// text is line-oriented and callers parse it.
	ginkgo.It("escapes a newline so the refusal stays one line", func() {
		_, err := attentionaskpost.ValidatedExpiresAt("bad\nANSWERED: x", now)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).NotTo(gomega.ContainSubstring("\n"))
		gomega.Expect(err.Error()).To(gomega.ContainSubstring(`\n`))
	})

	ginkgo.It("escapes a non-ASCII control character", func() {
		_, err := attentionaskpost.ValidatedExpiresAt("bad\u0085x", now)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).NotTo(gomega.ContainSubstring("\u0085"))
		gomega.Expect(err.Error()).To(gomega.ContainSubstring(`\x85`))
	})

	ginkgo.It("treats an ISO week date as naive", func() {
		_, err := attentionaskpost.ValidatedExpiresAt("2026-W51-2", now)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("carries no timezone offset"))
	})

	ginkgo.DescribeTable("treats a basic-format naive timestamp as naive",
		func(raw string) {
			_, err := attentionaskpost.ValidatedExpiresAt(raw, now)
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(err.Error()).To(gomega.ContainSubstring("carries no timezone offset"))
		},
		ginkgo.Entry("basic hour", "20261215T12"),
		ginkgo.Entry("basic hour-minute", "20261215T1204"),
	)

	// ⚠️ Python rejects week 54/00 and day 8/0, so these are unparseable, not naive.
	ginkgo.DescribeTable("rejects an out-of-range ISO week date",
		func(raw string) {
			_, err := attentionaskpost.ValidatedExpiresAt(raw, now)
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(err.Error()).To(gomega.ContainSubstring("is not an RFC3339 timestamp"))
		},
		ginkgo.Entry("week 54", "2026-W54-1"),
		ginkgo.Entry("week 00", "2026-W00-1"),
		ginkgo.Entry("day 8", "2026-W51-8"),
		ginkgo.Entry("day 0", "2026-W51-0"),
	)

	ginkgo.It("refuses a past deadline with the captured message", func() {
		_, err := attentionaskpost.ValidatedExpiresAt("2020-01-01T00:00:00Z", now)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.Equal(msgExpiresPast))
	})

	// ⚠️ Python's fromisoformat accepts a naive timestamp, so this refusal class must
	// stay reachable even though Go's RFC3339 layout rejects the input outright.
	ginkgo.It("refuses a timestamp carrying no timezone offset", func() {
		_, err := attentionaskpost.ValidatedExpiresAt("2026-12-15T00:00:00", now)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("carries no timezone offset"))
	})
})

var _ = ginkgo.Describe("ExpiresAtOrDefault", func() {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

	ginkgo.AfterEach(func() {
		gomega.Expect(os.Unsetenv("ATTENTION_ASK_TTL_HOURS")).To(gomega.Succeed())
	})

	ginkgo.It("defaults to now plus the default TTL", func() {
		value, err := attentionaskpost.ExpiresAtOrDefault("", now)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(value).To(gomega.Equal("2026-12-15T12:00:00+00:00"))
	})

	ginkgo.It("honours the environment TTL rather than the constant", func() {
		gomega.Expect(os.Setenv("ATTENTION_ASK_TTL_HOURS", "1")).To(gomega.Succeed())
		value, err := attentionaskpost.ExpiresAtOrDefault("", now)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(value).To(gomega.Equal("2026-12-14T13:00:00+00:00"))
	})

	ginkgo.It("validates a caller-supplied value", func() {
		_, err := attentionaskpost.ExpiresAtOrDefault("not-a-date", now)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.Equal(msgExpiresUnparseable))
	})
})

var _ = ginkgo.Describe("BuildOptions", func() {
	ginkgo.It("marks the recommended label", func() {
		options, err := attentionaskpost.BuildOptions([]string{"a", "b"}, "b")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(options).To(gomega.Equal([]attentionaskpost.Option{
			{Label: "a", Recommended: false},
			{Label: "b", Recommended: true},
		}))
	})

	ginkgo.It("marks nothing when no recommendation is given", func() {
		options, err := attentionaskpost.BuildOptions([]string{"a"}, "")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(options).To(gomega.Equal([]attentionaskpost.Option{
			{Label: "a", Recommended: false},
		}))
	})

	ginkgo.It("refuses an empty label", func() {
		_, err := attentionaskpost.BuildOptions([]string{"a", "  "}, "")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.Equal("--option must not be empty"))
	})

	ginkgo.It("refuses a recommendation that is not one of the labels", func() {
		_, err := attentionaskpost.BuildOptions([]string{"a", "b"}, "z")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.Equal(msgRecommendNotAnOption))
	})
})

var _ = ginkgo.Describe("OptionLabels", func() {
	ginkgo.It("extracts the labels", func() {
		gomega.Expect(attentionaskpost.OptionLabels([]attentionaskpost.Option{
			{Label: "a"}, {Label: "b"},
		})).To(gomega.Equal([]string{"a", "b"}))
	})

	ginkgo.It("returns an empty slice for no options", func() {
		gomega.Expect(attentionaskpost.OptionLabels(nil)).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("SubjectOf", func() {
	ginkgo.It("returns nil for an empty value", func() {
		subject, err := attentionaskpost.SubjectOf("   ")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(subject).To(gomega.BeNil())
	})

	ginkgo.It("parses kind:vault:name", func() {
		subject, err := attentionaskpost.SubjectOf("task:private-personal:Some Task Title")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(subject).To(gomega.Equal(&attentionaskpost.Subject{
			Kind: "task", Vault: "private-personal", Name: "Some Task Title",
		}))
	})

	// ⚠️ A page title routinely contains colons, so the split must keep them.
	ginkgo.It("keeps colons inside the page name", func() {
		subject, err := attentionaskpost.SubjectOf("task:v:Re: the 2026-12-09 probe")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(subject).To(gomega.Equal(&attentionaskpost.Subject{
			Kind: "task", Vault: "v", Name: "Re: the 2026-12-09 probe",
		}))
	})

	ginkgo.It("refuses a malformed value with the captured message", func() {
		_, err := attentionaskpost.SubjectOf("badformat")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.Equal(msgSubjectPage))
	})

	ginkgo.It("is a SubjectPageError, not a ConfigRefusedError", func() {
		_, err := attentionaskpost.SubjectOf("badformat")
		var subjectPage attentionaskpost.SubjectPageError
		gomega.Expect(stderrors.As(err, &subjectPage)).To(gomega.BeTrue())
		var refused attentionaskpost.ConfigRefusedError
		gomega.Expect(stderrors.As(err, &refused)).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("ResolvedSessionID", func() {
	ginkgo.It("returns the session id when present", func() {
		gomega.Expect(attentionaskpost.ResolvedSessionID(map[string]string{
			"CLAUDE_CODE_SESSION_ID": "abc",
		})).To(gomega.Equal("abc"))
	})

	ginkgo.It("returns empty when absent", func() {
		gomega.Expect(attentionaskpost.ResolvedSessionID(map[string]string{})).To(gomega.BeEmpty())
	})
})
