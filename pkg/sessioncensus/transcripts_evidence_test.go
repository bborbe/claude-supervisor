// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

type fakeTranscriptLister struct {
	dirs     []pkg.TranscriptDir
	dirsErr  error
	files    map[string][]pkg.TranscriptFile
	fileErrs map[string]error
}

func (f *fakeTranscriptLister) Dirs(context.Context, string) ([]pkg.TranscriptDir, error) {
	return f.dirs, f.dirsErr
}

func (f *fakeTranscriptLister) Files(_ context.Context, dir string) ([]pkg.TranscriptFile, error) {
	if err := f.fileErrs[dir]; err != nil {
		return nil, err
	}
	return f.files[dir], nil
}

var _ = ginkgo.Describe("ScanTranscriptEvidence", func() {
	const id = "22222222-2222-2222-2222-222222222222"

	ctx := context.Background()

	ginkgo.It("answers missing when every directory was listed and none holds the id", func() {
		lister := &fakeTranscriptLister{
			dirs:  []pkg.TranscriptDir{{Path: "/p/one"}},
			files: map[string][]pkg.TranscriptFile{"/p/one": {{Name: "other.jsonl", Path: "/p/one/other.jsonl"}}},
		}
		snapshot := ScanTranscriptEvidence(ctx, lister, "/p")
		gomega.Expect(snapshot.Lookup(ctx, id).Status).To(gomega.Equal(TranscriptStatusMissing))
	})

	ginkgo.It("answers found with the file's mtime", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, id+".jsonl")
		gomega.Expect(os.WriteFile(path, []byte("{}\n"), 0o600)).To(gomega.Succeed())
		mtime := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
		gomega.Expect(os.Chtimes(path, mtime, mtime)).To(gomega.Succeed())

		lister := &fakeTranscriptLister{
			dirs:  []pkg.TranscriptDir{{Path: dir}},
			files: map[string][]pkg.TranscriptFile{dir: {{Name: id + ".jsonl", Path: path}}},
		}
		evidence := ScanTranscriptEvidence(ctx, lister, "/p").Lookup(ctx, id)
		gomega.Expect(evidence.Status).To(gomega.Equal(TranscriptStatusFound))
		gomega.Expect(evidence.Mtime).NotTo(gomega.BeNil())
		gomega.Expect(evidence.Mtime.Equal(mtime)).To(gomega.BeTrue())
	})

	ginkgo.It("answers ambiguous when two directories hold the id", func() {
		lister := &fakeTranscriptLister{
			dirs: []pkg.TranscriptDir{{Path: "/p/one"}, {Path: "/p/two"}},
			files: map[string][]pkg.TranscriptFile{
				"/p/one": {{Name: id + ".jsonl", Path: "/p/one/" + id + ".jsonl"}},
				"/p/two": {{Name: id + ".jsonl", Path: "/p/two/" + id + ".jsonl"}},
			},
		}
		gomega.Expect(ScanTranscriptEvidence(ctx, lister, "/p").Lookup(ctx, id).Status).
			To(gomega.Equal(TranscriptStatusAmbiguous))
	})

	ginkgo.It("answers unknown when a directory cannot be listed and nothing matched", func() {
		lister := &fakeTranscriptLister{
			dirs:     []pkg.TranscriptDir{{Path: "/p/one"}, {Path: "/p/two"}},
			fileErrs: map[string]error{"/p/two": errors.New("permission denied")},
			files:    map[string][]pkg.TranscriptFile{"/p/one": {}},
		}
		gomega.Expect(ScanTranscriptEvidence(ctx, lister, "/p").Lookup(ctx, id).Status).
			To(gomega.Equal(TranscriptStatusUnknown))
	})

	ginkgo.It("answers ambiguous when one match sits beside an unreadable directory", func() {
		lister := &fakeTranscriptLister{
			dirs:     []pkg.TranscriptDir{{Path: "/p/one"}, {Path: "/p/two"}},
			fileErrs: map[string]error{"/p/two": errors.New("permission denied")},
			files: map[string][]pkg.TranscriptFile{
				"/p/one": {{Name: id + ".jsonl", Path: "/p/one/" + id + ".jsonl"}},
			},
		}
		gomega.Expect(ScanTranscriptEvidence(ctx, lister, "/p").Lookup(ctx, id).Status).
			To(gomega.Equal(TranscriptStatusAmbiguous))
	})

	ginkgo.It("answers unknown when the projects directory cannot be listed", func() {
		lister := &fakeTranscriptLister{dirsErr: errors.New("no such directory")}
		gomega.Expect(ScanTranscriptEvidence(ctx, lister, "/p").Lookup(ctx, id).Status).
			To(gomega.Equal(TranscriptStatusUnknown))
	})

	ginkgo.It("answers unknown for an empty projects dir", func() {
		gomega.Expect(ScanTranscriptEvidence(ctx, &fakeTranscriptLister{}, "").Lookup(ctx, id).Status).
			To(gomega.Equal(TranscriptStatusUnknown))
	})
})
