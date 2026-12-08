// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// modelSwitchFakeTab answers Text with a fixed screen and records every
// SendText call, so a spec can tell "pressed Enter once" from "pressed nothing".
type modelSwitchFakeTab struct {
	screen string
	sends  []string
}

func (f *modelSwitchFakeTab) Spawn(context.Context, TabSpawnOptions) (string, error) {
	return "", nil
}

func (f *modelSwitchFakeTab) Activate(context.Context, string) error { return nil }

func (f *modelSwitchFakeTab) SendText(_ context.Context, _ string, text string) error {
	f.sends = append(f.sends, text)
	return nil
}

func (f *modelSwitchFakeTab) Text(context.Context, string) (string, error) {
	return f.screen, nil
}

// modelSwitchDialog is the pane text measured on the live daemon on 2026-12-08
// after `/model claude-haiku-5-5` in a tab, with the SGR escapes the real read
// interleaves.
const modelSwitchDialog = "\x1b[1mSwitch model?\x1b[0m\n" +
	"Your next response will be slower and use more tokens\n\n" +
	"This conversation is cached for the current model.\n\n" +
	"\x1b[2m❯ 1. Yes, switch to Haiku 5.5\x1b[0m\n" +
	"  2. No, go back\n\n" +
	"Enter to confirm · Esc to cancel"

var _ = ginkgo.Describe("ConfirmModelSwitch", func() {
	original := modelSwitchConfirmInterval

	ginkgo.BeforeEach(func() {
		modelSwitchConfirmInterval = time.Millisecond
	})
	ginkgo.AfterEach(func() {
		modelSwitchConfirmInterval = original
	})

	ginkgo.It("presses Enter once when the model dialog is showing", func() {
		tabs := &modelSwitchFakeTab{screen: modelSwitchDialog}
		gomega.Expect(ConfirmModelSwitch(
			context.Background(), tabs, "119", "/model claude-haiku-5-5",
		)).To(gomega.Succeed())
		gomega.Expect(tabs.sends).To(gomega.Equal([]string{""}))
	})

	ginkgo.It("leaves the pane untouched when no dialog appears", func() {
		tabs := &modelSwitchFakeTab{screen: "❯ \n  ⎿ Set model to Haiku 5.5"}
		gomega.Expect(ConfirmModelSwitch(
			context.Background(), tabs, "119", "/model claude-haiku-5-5",
		)).To(gomega.Succeed())
		gomega.Expect(tabs.sends).To(gomega.BeEmpty())
	})

	ginkgo.It("does nothing for a command that is not /model", func() {
		tabs := &modelSwitchFakeTab{screen: modelSwitchDialog}
		for _, command := range []string{"/effort high", "/compact", "/reload-plugins"} {
			gomega.Expect(ConfirmModelSwitch(
				context.Background(), tabs, "119", command,
			)).To(gomega.Succeed())
		}
		gomega.Expect(tabs.sends).To(gomega.BeEmpty())
	})

	ginkgo.It("does not confirm a dialog whose confirm key is not Enter", func() {
		tabs := &modelSwitchFakeTab{screen: "Switch model?\n❯ 1. Yes\n  2. No"}
		gomega.Expect(ConfirmModelSwitch(
			context.Background(), tabs, "119", "/model opus",
		)).To(gomega.Succeed())
		gomega.Expect(tabs.sends).To(gomega.BeEmpty())
	})
})
