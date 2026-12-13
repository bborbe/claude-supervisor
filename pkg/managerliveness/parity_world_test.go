// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/gomega"
)

// baseNow is the frozen epoch every fixture starts from. It is deliberately in the
// past relative to the wall clock: a file the tool writes carries a real (newer)
// mtime, which is how the harness tells "written by this step" from "seeded".
const baseNow = 1_760_000_000

// realFloor: any mtime above this was written by a real clock, not seeded.
const realFloor = 1_780_000_000

// world is one isolated side (Go or Python) of a fixture: its own state tree.
type world struct {
	root string
}

func (w *world) p(rel string) string { return filepath.Join(w.root, rel) }

func (w *world) state() string    { return w.p("state") }
func (w *world) gate() string     { return w.p("gate") }
func (w *world) projects() string { return w.p("projects") }
func (w *world) vault() string    { return w.p("vault") }
func (w *world) sessions() string { return w.p("sessions") }
func (w *world) wm() string       { return w.p("wm") }

// put writes a file whose mtime is `age` seconds before baseNow.
func (w *world) put(rel, content string, age float64) {
	target := w.p(rel)
	gomega.Expect(os.MkdirAll(filepath.Dir(target), 0o755)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(target, []byte(content), 0o644)).To(gomega.Succeed())
	setMtime(target, baseNow-age)
}

func setMtime(path string, epoch float64) {
	seconds := int64(epoch)
	stamp := time.Unix(seconds, int64((epoch-float64(seconds))*1e9))
	gomega.Expect(os.Chtimes(path, stamp, stamp)).To(gomega.Succeed())
}

// arms writes a `<slug>.arms` ring from arm offsets (seconds before baseNow).
func arms(slug string, interval int, offsets ...float64) func(*world) {
	return func(w *world) {
		var text strings.Builder
		for _, offset := range offsets {
			if interval > 0 {
				fmt.Fprintf(&text, "%.0f %d\n", baseNow-offset, interval)
			} else {
				fmt.Fprintf(&text, "%.0f\n", baseNow-offset)
			}
		}
		w.put("state/"+slug+".arms", text.String(), 0)
	}
}

func all(fns ...func(*world)) func(*world) {
	return func(w *world) {
		for _, fn := range fns {
			fn(w)
		}
	}
}

// file seeds a state file with an age.
func file(name, content string, age float64) func(*world) {
	return func(w *world) { w.put("state/"+name, content, age) }
}

// page seeds a vault page.
func page(rel, content string) func(*world) {
	return func(w *world) { w.put("vault/"+rel, content, 0) }
}

// transcript seeds a session transcript under the projects tree.
func transcript(sessionID string, age float64) func(*world) {
	return func(w *world) { w.put("projects/-proj/"+sessionID+".jsonl", "{}\n", age) }
}

// heartbeat seeds a gate heartbeat for a subject base.
func heartbeat(vault, base string, age float64) func(*world) {
	return func(w *world) { w.put("gate/"+vault+"/"+base+".heartbeat", "", age) }
}

// fakeWorkers answers a manager's live workers from the fixture.
type fakeWorkers struct {
	workers []string
	known   bool
}

func (f fakeWorkers) LiveWorkers(context.Context, string) ([]string, bool) {
	return f.workers, f.known
}

// fakeRegistry answers whether the identity registry holds a session.
type fakeRegistry struct{ value *bool }

func (f fakeRegistry) Holds(string) *bool { return f.value }
