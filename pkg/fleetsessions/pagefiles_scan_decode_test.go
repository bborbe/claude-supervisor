// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetsessions

import (
	"context"
	"encoding/binary"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// These specs live in package fleetsessions (not fleetsessions_test) because
// the bulk record parser they exercise is unexported. Ginkgo's registry is
// process-wide, so they run under TestFleetSessions in fleetsessions_test.go;
// no second RunSpecs entrypoint may be added (Ginkgo refuses to rerun a suite
// in one binary). Qualified ginkgo/gomega imports follow
// pkg/pkg_suite_test.go's convention for in-package specs.

// buildBulkPageRecord builds one synthetic getattrlistbulk record in the
// kernel's wire layout: 4-byte record length, 20-byte attribute_set_t, then the
// present attributes in kernel order (name attrreference, objtype, modtime,
// optional dir size, optional file size) and the NUL-terminated name last.
func buildBulkPageRecord(
	name string,
	objType uint32,
	modTime time.Time,
	size int64,
	dirBit, fileBit bool,
) []byte {
	common := uint32(attrCMNName | attrCMNObjType | attrCMNModTime)
	var dirattr, fileattr uint32
	if dirBit {
		dirattr = attrDirDataLength
	}
	if fileBit {
		fileattr = attrFileDataLength
	}
	extra := 0
	if dirBit {
		extra += attrOffLen
	}
	if fileBit {
		extra += attrOffLen
	}
	pos := attrRecordHeaderLen + attrReturnedSetLen
	nameStart := pos + attrRefLen + attrObjTypeLen + attrTimespecLen + extra
	recordLen := nameStart + len(name) + 1
	rec := make([]byte, recordLen)
	binary.LittleEndian.PutUint32(rec[0:], uint32(recordLen))
	ret := rec[attrRecordHeaderLen : attrRecordHeaderLen+attrReturnedSetLen]
	binary.LittleEndian.PutUint32(ret[0:4], common)
	binary.LittleEndian.PutUint32(ret[8:12], dirattr)
	binary.LittleEndian.PutUint32(ret[12:16], fileattr)
	// Name attrreference: offset is relative to the attrreference's own start.
	binary.LittleEndian.PutUint32(rec[pos:], uint32(int32(nameStart-pos))) // #nosec G115 -- test fixture
	binary.LittleEndian.PutUint32(rec[pos+4:], uint32(len(name)+1))
	pos += attrRefLen
	binary.LittleEndian.PutUint32(rec[pos:], objType)
	pos += attrObjTypeLen
	binary.LittleEndian.PutUint64(rec[pos:], uint64(modTime.Unix()))
	binary.LittleEndian.PutUint64(rec[pos+8:], uint64(modTime.Nanosecond()))
	pos += attrTimespecLen
	if dirBit {
		binary.LittleEndian.PutUint64(rec[pos:], uint64(size))
		pos += attrOffLen
	}
	if fileBit {
		binary.LittleEndian.PutUint64(rec[pos:], uint64(size))
	}
	copy(rec[nameStart:], name)
	return rec
}

// rawBulkRecord assembles a record from the returned size bits and the exact
// bytes after the name reference, with the name placed at the end of the record
// and no NUL terminator. It builds the malformed shapes the specs reject.
func rawBulkRecord(name string, dirattr, fileattr uint32, afterRef []byte) []byte {
	pos := attrRecordHeaderLen + attrReturnedSetLen
	nameStart := pos + attrRefLen + len(afterRef)
	rec := make([]byte, nameStart+len(name))
	binary.LittleEndian.PutUint32(rec[0:], uint32(len(rec)))
	ret := rec[attrRecordHeaderLen : attrRecordHeaderLen+attrReturnedSetLen]
	binary.LittleEndian.PutUint32(ret[0:4], uint32(attrCMNName|attrCMNObjType|attrCMNModTime))
	binary.LittleEndian.PutUint32(ret[8:12], dirattr)
	binary.LittleEndian.PutUint32(ret[12:16], fileattr)
	binary.LittleEndian.PutUint32(rec[pos:], uint32(nameStart-pos))
	binary.LittleEndian.PutUint32(rec[pos+4:], uint32(len(name)))
	copy(rec[nameStart:], name)
	copy(rec[pos+attrRefLen:], afterRef)
	return rec
}

var _ = ginkgo.Describe("parseBulkPageDirRecord", func() {
	base := time.Unix(1_700_000_000, 123_456_789)

	type want struct {
		name      string
		objType   uint32
		size      int64
		sizeKnown bool
	}
	cases := []struct {
		name string
		rec  []byte
		want want
	}{
		{
			name: "regular file carries its size and modtime",
			rec:  buildBulkPageRecord("a.md", vnodeTypeReg, base, 1234, false, true),
			want: want{name: "a.md", objType: vnodeTypeReg, size: 1234, sizeKnown: true},
		},
		{
			name: "directory is typed as a directory",
			rec:  buildBulkPageRecord("sub.md", vnodeTypeDir, base, 4096, true, false),
			want: want{name: "sub.md", objType: vnodeTypeDir, size: 4096, sizeKnown: true},
		},
		{
			name: "symlink has no size attribute",
			rec:  buildBulkPageRecord("link.md", 5, base, 0, false, false),
			want: want{name: "link.md", objType: 5, size: 0, sizeKnown: false},
		},
	}
	for _, tc := range cases {
		ginkgo.It(tc.name, func() {
			entry, err := parseBulkPageDirRecord(tc.rec)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(entry.name).To(gomega.Equal(tc.want.name))
			gomega.Expect(entry.objType).To(gomega.Equal(tc.want.objType))
			gomega.Expect(entry.size).To(gomega.Equal(tc.want.size))
			gomega.Expect(entry.sizeKnown).To(gomega.Equal(tc.want.sizeKnown))
			gomega.Expect(entry.modTime.Equal(base)).To(gomega.BeTrue())
		})
	}

	ginkgo.It("keeps a name that carries no NUL terminator", func() {
		rec := rawBulkRecord("a.md", 0, 0, make([]byte, attrObjTypeLen+attrTimespecLen))
		entry, err := parseBulkPageDirRecord(rec)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(entry.name).To(gomega.Equal("a.md"))
	})

	ginkgo.It("rejects a record shorter than the returned attribute set", func() {
		_, err := parseBulkPageDirRecord([]byte{1, 2, 3})
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("rejects a record missing a required common attribute", func() {
		rec := buildBulkPageRecord("a.md", vnodeTypeReg, base, 1, false, true)
		binary.LittleEndian.PutUint32(rec[attrRecordHeaderLen:], 0)
		_, err := parseBulkPageDirRecord(rec)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("rejects a negative name-reference offset", func() {
		rec := buildBulkPageRecord("a.md", vnodeTypeReg, base, 1, false, true)
		pos := attrRecordHeaderLen + attrReturnedSetLen
		binary.LittleEndian.PutUint32(rec[pos:], uint32(0xFFFFFFFF)) // -1 as int32
		_, err := parseBulkPageDirRecord(rec)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("rejects a name reference pointing outside the record", func() {
		rec := buildBulkPageRecord("a.md", vnodeTypeReg, base, 1, false, true)
		pos := attrRecordHeaderLen + attrReturnedSetLen
		binary.LittleEndian.PutUint32(rec[pos:], uint32(int32(1_000_000))) // #nosec G115 -- test fixture
		_, err := parseBulkPageDirRecord(rec)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("rejects a zero-length name reference", func() {
		rec := buildBulkPageRecord("a.md", vnodeTypeReg, base, 1, false, true)
		pos := attrRecordHeaderLen + attrReturnedSetLen
		binary.LittleEndian.PutUint32(rec[pos+4:], 0)
		_, err := parseBulkPageDirRecord(rec)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("rejects a record truncated before the objtype", func() {
		_, err := parseBulkPageDirRecord(rawBulkRecord("a", 0, 0, nil))
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("rejects a record truncated before the modtime", func() {
		_, err := parseBulkPageDirRecord(rawBulkRecord("a", 0, 0, make([]byte, attrObjTypeLen)))
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("rejects a record truncated before a declared file size", func() {
		rec := rawBulkRecord(
			"a", 0, attrFileDataLength, make([]byte, attrObjTypeLen+attrTimespecLen),
		)
		_, err := parseBulkPageDirRecord(rec)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("rejects a record truncated before a declared directory size", func() {
		rec := rawBulkRecord(
			"a", attrDirDataLength, 0, make([]byte, attrObjTypeLen+attrTimespecLen),
		)
		_, err := parseBulkPageDirRecord(rec)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})

var _ = ginkgo.Describe("parseBulkPageDirBuffer", func() {
	base := time.Unix(1_700_000_000, 0)

	ginkgo.It("decodes several concatenated records", func() {
		first := buildBulkPageRecord("a.md", vnodeTypeReg, base, 10, false, true)
		second := buildBulkPageRecord("b.md", vnodeTypeReg, base.Add(time.Minute), 20, false, true)
		buf := append(append([]byte{}, first...), second...)
		entries, err := parseBulkPageDirBuffer(buf, 2)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(entries).To(gomega.HaveLen(2))
		gomega.Expect(entries[0].name).To(gomega.Equal("a.md"))
		gomega.Expect(entries[0].size).To(gomega.Equal(int64(10)))
		gomega.Expect(entries[1].name).To(gomega.Equal("b.md"))
		gomega.Expect(entries[1].size).To(gomega.Equal(int64(20)))
	})

	ginkgo.It("rejects a record length that runs past the buffer", func() {
		rec := buildBulkPageRecord("a.md", vnodeTypeReg, base, 10, false, true)
		binary.LittleEndian.PutUint32(rec[0:], uint32(len(rec)+100))
		_, err := parseBulkPageDirBuffer(rec, 1)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("rejects a record length below the header plus returned set", func() {
		rec := buildBulkPageRecord("a.md", vnodeTypeReg, base, 10, false, true)
		binary.LittleEndian.PutUint32(rec[0:], uint32(attrRecordHeaderLen+attrReturnedSetLen-1))
		_, err := parseBulkPageDirBuffer(rec, 1)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("rejects a buffer too short for the declared count", func() {
		rec := buildBulkPageRecord("a.md", vnodeTypeReg, base, 10, false, true)
		_, err := parseBulkPageDirBuffer(rec, 2)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})

var _ = ginkgo.Describe("fillUnknownPageDirSizes", func() {
	ginkgo.It("stops on a cancelled context before resolving any entry", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		entries := []dirEntryInfo{{name: "link.md", objType: 5}}
		result := fillUnknownPageDirSizes(ctx, ginkgo.GinkgoT().TempDir(), entries)
		gomega.Expect(result).To(gomega.BeEmpty())
	})
})
