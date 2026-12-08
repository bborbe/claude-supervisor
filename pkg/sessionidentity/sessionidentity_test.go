// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionidentity_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

func TestSessionIdentity(t *testing.T) {
	// A cache path of our own, so a pid-keyed store never reads the operator's.
	file, err := os.CreateTemp("", "sessionidentity-cache-*.json")
	if err != nil {
		t.Fatalf("temp cache: %v", err)
	}
	_ = file.Close()
	_ = os.Remove(file.Name())
	_ = os.Setenv("SUPERVISOR_START_CACHE", file.Name())
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Session Identity Suite")
}

var _ = ginkgo.Describe("RecordStartEpoch", func() {
	ginkgo.It("parses a record's procStart as UTC", func() {
		epoch, ok := sessionidentity.RecordStartEpoch("Wed Sep 30 19:18:21 2026")
		gomega.Expect(ok).To(gomega.BeTrue())
		want := time.Date(2026, time.September, 30, 19, 18, 21, 0, time.UTC).Unix()
		gomega.Expect(epoch).To(gomega.Equal(want))
	})

	ginkgo.It("refuses an empty value", func() {
		_, ok := sessionidentity.RecordStartEpoch("   ")
		gomega.Expect(ok).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("Registry.Read", func() {
	ginkgo.It("reports an unreadable directory as not-read, not empty", func() {
		entries, ok := sessionidentity.NewRegistry(filepath.Join(ginkgo.GinkgoT().TempDir(), "missing")).Read()
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(entries).To(gomega.BeNil())
	})

	ginkgo.It("carries identity fields", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeRecord(dir, "s1.json", map[string]any{
			"sessionId":   "s1",
			"pid":         999999,
			"status":      "busy",
			"name":        "Now",
			"cwd":         "/tmp/w",
			"nameSource":  "peer",
			"formerNames": []any{map[string]any{"name": "Old"}, "Bare"},
		})
		entries, ok := sessionidentity.NewRegistry(dir).Read()
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(entries).To(gomega.HaveKey("s1"))
		entry := entries["s1"]
		gomega.Expect(entry.Status).To(gomega.Equal("busy"))
		gomega.Expect(entry.Name).To(gomega.Equal("Now"))
		gomega.Expect(entry.CWD).To(gomega.Equal("/tmp/w"))
		gomega.Expect(entry.NameSource).To(gomega.Equal("peer"))
		gomega.Expect(entry.FormerNames).To(gomega.Equal([]string{"Old", "Bare"}))
	})

	ginkgo.It("reports a gone pid as not-alive", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeRecord(dir, "gone.json", map[string]any{"sessionId": "gone", "pid": 999999})
		entries, _ := sessionidentity.NewRegistry(dir).Read()
		gomega.Expect(entries["gone"].Alive).NotTo(gomega.BeNil())
		gomega.Expect(*entries["gone"].Alive).To(gomega.BeFalse())
	})

	ginkgo.It("reports an occupied pid with no procStart as cannot-tell", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeRecord(dir, "unknown.json", map[string]any{"sessionId": "unknown", "pid": os.Getpid()})
		entries, _ := sessionidentity.NewRegistry(dir).Read()
		gomega.Expect(entries["unknown"].Alive).To(gomega.BeNil())
	})

	ginkgo.It("reports a matching procStart as alive", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeRecord(dir, "live.json", map[string]any{
			"sessionId": "live", "pid": os.Getpid(), "procStart": myProcStartUTC(),
		})
		entries, _ := sessionidentity.NewRegistry(dir).Read()
		gomega.Expect(entries["live"].Alive).NotTo(gomega.BeNil())
		gomega.Expect(*entries["live"].Alive).To(gomega.BeTrue())
	})

	ginkgo.It("reports a mismatching procStart as not-alive", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeRecord(dir, "stale.json", map[string]any{
			"sessionId": "stale", "pid": os.Getpid(), "procStart": "Wed Sep 30 19:18:21 2026",
		})
		entries, _ := sessionidentity.NewRegistry(dir).Read()
		gomega.Expect(entries["stale"].Alive).NotTo(gomega.BeNil())
		gomega.Expect(*entries["stale"].Alive).To(gomega.BeFalse())
	})

	ginkgo.It("reports cannot-tell when a record carries no pid", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeRecord(dir, "nopid.json", map[string]any{"sessionId": "nopid"})
		entries, _ := sessionidentity.NewRegistry(dir).Read()
		gomega.Expect(entries["nopid"].Alive).To(gomega.BeNil())
	})

	ginkgo.It("keeps a live claimant alive when two files claim one id and both pids are occupied", func() {
		dir := ginkgo.GinkgoT().TempDir()
		// a.json: this process, matching procStart -> alive. b.json: the parent
		// process, mismatching procStart -> not alive. The live claimant must win
		// whichever file is read last.
		writeRecord(dir, "a.json", map[string]any{
			"sessionId": "dup", "pid": os.Getpid(), "procStart": myProcStartUTC(),
		})
		writeRecord(dir, "b.json", map[string]any{
			"sessionId": "dup", "pid": os.Getppid(), "procStart": "Wed Sep 30 19:18:21 2026",
		})
		entries, _ := sessionidentity.NewRegistry(dir).Read()
		gomega.Expect(entries["dup"].Alive).NotTo(gomega.BeNil())
		gomega.Expect(*entries["dup"].Alive).To(gomega.BeTrue())
	})
})

var _ = ginkgo.Describe("Registry.ReadEntries", func() {
	ginkgo.It("preserves two files claiming one session id", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeRecord(dir, "a.json", map[string]any{"sessionId": "dup", "pid": 1})
		writeRecord(dir, "b.json", map[string]any{"sessionId": "dup", "pid": 2})
		records, ok := sessionidentity.NewRegistry(dir).ReadEntries()
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(records).To(gomega.HaveLen(2))
		gomega.Expect(records[0].Path).To(gomega.HaveSuffix("a.json"))
		gomega.Expect(records[1].Path).To(gomega.HaveSuffix("b.json"))
	})

	ginkgo.It("reports an unreadable directory as not-read", func() {
		records, ok := sessionidentity.NewRegistry(filepath.Join(ginkgo.GinkgoT().TempDir(), "missing")).ReadEntries()
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(records).To(gomega.BeNil())
	})
})

// writeRecord writes one registry JSON file into dir.
func writeRecord(dir, name string, rec map[string]any) {
	encoded, err := json.Marshal(rec)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(os.WriteFile(filepath.Join(dir, name), encoded, 0o600)).To(gomega.Succeed())
}

// myProcStartUTC returns this process's start time as the UTC ctime string a
// registry record carries, so a matching record proves identity.
func myProcStartUTC() string {
	out, err := exec.Command("ps", "-o", "lstart=", "-p", strconv.Itoa(os.Getpid())).Output()
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	collapsed := strings.Join(strings.Fields(string(out)), " ")
	local, err := time.ParseInLocation("Mon Jan 2 15:04:05 2006", collapsed, time.Local)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return local.UTC().Format("Mon Jan 2 15:04:05 2006")
}
