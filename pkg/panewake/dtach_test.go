// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package panewake_test

import (
	"bytes"
	"context"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/panewake"
)

// dtachAttachedPS is a `ps -axww -o pid=,ppid=,tty=,args=` capture of one
// dtach-wrapped tab session: the claude process runs on the dtach server's pty
// (ttys017) while the pane carries the dtach attach client's tty (ttys002).
const dtachAttachedPS = ` 8889  2373 ttys002 -zsh
32689 32684 ttys002 dtach -A /tmp/cc-detach-501/cc-32689.sock -r winch -z env CC_DETACHED=1 cc-private-deepseek --resume d8f4586e
34056 32689 ??      dtach -A /tmp/cc-detach-501/cc-32689.sock -r winch -z env CC_DETACHED=1 cc-private-deepseek --resume d8f4586e
34058 34056 ttys017 claude --settings {"theme":"custom:private-blue"} --resume d8f4586e
`

// dtachDetachedPS is the same session with no attach client: the dtach server
// and its claude child are alive and the socket is live, and no process on any
// pane tty carries the socket argv.
const dtachDetachedPS = `34056 32689 ??      dtach -A /tmp/cc-detach-501/cc-32689.sock -r winch -z env CC_DETACHED=1 cc-private-deepseek --resume e3328423
34058 34056 ttys017 claude --settings {"theme":"custom:private-blue"} --resume e3328423
`

func intPtr(value int) *int { return &value }

// dtachEffects builds the wake's effects for a dtach fixture. `sends` records
// every payload SendText would type, so a test can prove no send happened.
func dtachEffects(
	records []panewake.LiveRecord,
	pidTTYs map[int]string,
	snap pkg.DtachSnapshot,
	sends *[]string,
) panewake.Effects {
	return panewake.Effects{
		LiveRecords: func(context.Context) ([]panewake.LiveRecord, string) {
			return records, ""
		},
		Panes: func(context.Context) ([]panewake.Pane, bool) {
			return []panewake.Pane{{ID: "pane-1", TTY: "/dev/ttys002"}}, true
		},
		PIDTTYs: func(context.Context, []int) (map[int]string, bool) { return pidTTYs, true },
		DtachSnapshot: func(context.Context) (pkg.DtachSnapshot, bool) {
			return snap, true
		},
		ReadPane: func(context.Context, string) *string {
			screen := "❯ \n"
			return &screen
		},
		OpenCard:        func(context.Context, string) *string { return nil },
		SubjectOf:       func(string) (string, string, string, bool) { return "", "", "", false },
		ManagerLiveness: func(context.Context, string, string, string) (string, bool) { return "", false },
		ManagerQuiet:    func(context.Context, string, string) (string, bool) { return "", false },
		SendText: func(_ context.Context, _ string, payload string) (int, error) {
			if sends != nil {
				*sends = append(*sends, payload)
			}
			return 0, nil
		},
		Sleep: func(context.Context, time.Duration) {},
	}
}

var _ = ginkgo.Describe("panewake dtach chain", func() {
	const sid = "d8f4586e-00da-494e-aead-4fce2766d8a7"

	ginkgo.It("resolves a dtach-wrapped session's pane through the attach client's tty", func() {
		records := []panewake.LiveRecord{{
			SessionID: sid, PID: intPtr(34058), Name: "worker", Alive: true,
		}}
		fx := dtachEffects(records, map[int]string{34058: "ttys017"},
			pkg.ParseDtachProcs(dtachAttachedPS), nil)
		var out, errOut bytes.Buffer

		code := panewake.Run(context.Background(), []string{"--session", sid}, &out, &errOut, fx)

		gomega.Expect(code).To(gomega.Equal(0))
		row := out.String()
		// The claude tty is the dtach server's pty; the pane is the attach client's tty.
		gomega.Expect(row).To(gomega.ContainSubstring(`"tty": "ttys017"`))
		gomega.Expect(row).To(gomega.ContainSubstring(`"pane": "pane-1"`))
		gomega.Expect(row).To(gomega.ContainSubstring(`"verdict": "wake"`))
		gomega.Expect(row).NotTo(gomega.ContainSubstring("skip:no-pane"))
	})

	ginkgo.It("reports a detached dtach session as skip:detached, not skip:no-pane", func() {
		records := []panewake.LiveRecord{{
			SessionID: sid, PID: intPtr(34058), Name: "worker", Alive: true,
		}}
		fx := dtachEffects(records, map[int]string{34058: "ttys017"},
			pkg.ParseDtachProcs(dtachDetachedPS), nil)
		var out, errOut bytes.Buffer

		code := panewake.Run(context.Background(), []string{"--session", sid}, &out, &errOut, fx)

		gomega.Expect(code).To(gomega.Equal(0))
		row := out.String()
		gomega.Expect(row).To(gomega.ContainSubstring(`"pane": null`))
		gomega.Expect(row).To(gomega.ContainSubstring(`"verdict": "skip:detached"`))
		gomega.Expect(row).NotTo(gomega.ContainSubstring("skip:no-pane"))
	})

	ginkgo.It("refuses two sessions resolving to one pane with no send", func() {
		const other = "11111111-2222-3333-4444-555555555555"
		records := []panewake.LiveRecord{
			{SessionID: sid, PID: intPtr(34058), Name: "worker-a", Alive: true},
			{SessionID: other, PID: intPtr(34059), Name: "worker-b", Alive: true},
		}
		// Two claude children under the same dtach server: same socket, same pane.
		ps := dtachAttachedPS + "34059 34056 ttys018 claude --resume 11111111\n"
		sends := &[]string{}
		fx := dtachEffects(records, map[int]string{34058: "ttys017", 34059: "ttys018"},
			pkg.ParseDtachProcs(ps), sends)
		var out, errOut bytes.Buffer

		code := panewake.Run(context.Background(),
			[]string{"--session", sid, "--session", other, "--send"}, &out, &errOut, fx)

		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(strings.Count(out.String(), `"verdict": "skip:ambiguous-pane"`)).
			To(gomega.Equal(2))
		gomega.Expect(*sends).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses a single-session wake whose pane another live session also holds", func() {
		const other = "11111111-2222-3333-4444-555555555555"
		records := []panewake.LiveRecord{
			{SessionID: sid, PID: intPtr(34058), Name: "worker-a", Alive: true},
			{SessionID: other, PID: intPtr(34059), Name: "worker-b", Alive: true},
		}
		ps := dtachAttachedPS + "34059 34056 ttys018 claude --resume 11111111\n"
		sends := &[]string{}
		fx := dtachEffects(records, map[int]string{34058: "ttys017", 34059: "ttys018"},
			pkg.ParseDtachProcs(ps), sends)
		var out, errOut bytes.Buffer

		// Production calls pane-wake with ONE --session; the other live session is
		// not in argv but still shares the pane.
		code := panewake.Run(context.Background(),
			[]string{"--session", sid, "--send"}, &out, &errOut, fx)

		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.ContainSubstring(`"verdict": "skip:ambiguous-pane"`))
		gomega.Expect(*sends).To(gomega.BeEmpty())
	})

	ginkgo.It("does not treat a duplicate --session argument as an ambiguous pane", func() {
		records := []panewake.LiveRecord{{
			SessionID: sid, PID: intPtr(34058), Name: "worker", Alive: true,
		}}
		fx := dtachEffects(records, map[int]string{34058: "ttys017"},
			pkg.ParseDtachProcs(dtachAttachedPS), nil)
		var out, errOut bytes.Buffer

		code := panewake.Run(context.Background(),
			[]string{"--session", sid, "--session", sid}, &out, &errOut, fx)

		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(strings.Count(out.String(), `"verdict": "wake"`)).To(gomega.Equal(2))
		gomega.Expect(out.String()).NotTo(gomega.ContainSubstring("skip:ambiguous-pane"))
	})

	ginkgo.It("resolves a mixed batch — one attached session and one detached", func() {
		const other = "11111111-2222-3333-4444-555555555555"
		records := []panewake.LiveRecord{
			{SessionID: sid, PID: intPtr(34058), Name: "worker-a", Alive: true},
			{SessionID: other, PID: intPtr(34061), Name: "worker-b", Alive: true},
		}
		ps := dtachAttachedPS +
			"34060     1 ?? dtach -A /tmp/cc-detach-501/cc-23889.sock -r winch\n" +
			"34061 34060 ttys039 claude --resume 11111111\n"
		fx := dtachEffects(records, map[int]string{34058: "ttys017", 34061: "ttys039"},
			pkg.ParseDtachProcs(ps), nil)
		var out, errOut bytes.Buffer

		code := panewake.Run(context.Background(),
			[]string{"--session", sid, "--session", other}, &out, &errOut, fx)

		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.ContainSubstring(`"pane": "pane-1"`))
		gomega.Expect(out.String()).To(gomega.ContainSubstring(`"verdict": "skip:detached"`))
	})

	ginkgo.It("exits 2 when the dtach snapshot read fails", func() {
		records := []panewake.LiveRecord{{
			SessionID: sid, PID: intPtr(34058), Name: "worker", Alive: true,
		}}
		fx := dtachEffects(records, map[int]string{34058: "ttys017"},
			pkg.ParseDtachProcs(dtachAttachedPS), nil)
		fx.DtachSnapshot = func(context.Context) (pkg.DtachSnapshot, bool) { return nil, false }
		var out, errOut bytes.Buffer

		code := panewake.Run(context.Background(), []string{"--session", sid}, &out, &errOut, fx)

		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(out.String()).To(gomega.ContainSubstring(`"error": "dtach snapshot failed"`))
	})

	ginkgo.It("leaves a plain non-dtach session's miss as skip:no-pane", func() {
		records := []panewake.LiveRecord{{
			SessionID: sid, PID: intPtr(4242), Name: "worker", Alive: true,
		}}
		ps := " 4242     1 ttys008 claude --resume d8f4586e\n"
		fx := dtachEffects(records, map[int]string{4242: "ttys008"},
			pkg.ParseDtachProcs(ps), nil)
		var out, errOut bytes.Buffer

		code := panewake.Run(context.Background(), []string{"--session", sid}, &out, &errOut, fx)

		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.ContainSubstring(`"verdict": "skip:no-pane"`))
	})
})
