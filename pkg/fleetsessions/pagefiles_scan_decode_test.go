// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetsessions

import (
	"context"
	"encoding/binary"
	"testing"
	"time"
)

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

func TestParseBulkPageDirRecord(t *testing.T) {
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
		t.Run(tc.name, func(t *testing.T) {
			entry, err := parseBulkPageDirRecord(tc.rec)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if entry.name != tc.want.name || entry.objType != tc.want.objType ||
				entry.size != tc.want.size || entry.sizeKnown != tc.want.sizeKnown ||
				!entry.modTime.Equal(base) {
				t.Fatalf("got %+v, want %+v", entry, tc.want)
			}
		})
	}
}

func TestParseBulkPageDirRecordRejectsMalformed(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	valid := func() []byte {
		return buildBulkPageRecord("a.md", vnodeTypeReg, base, 1, false, true)
	}
	namePos := attrRecordHeaderLen + attrReturnedSetLen
	retStart := attrRecordHeaderLen
	cases := map[string]func() []byte{
		"shorter than the returned attribute set": func() []byte { return []byte{1, 2, 3} },
		"missing a required common attribute": func() []byte {
			rec := valid()
			binary.LittleEndian.PutUint32(rec[retStart:], 0)
			return rec
		},
		"name reference pointing outside the record": func() []byte {
			rec := valid()
			binary.LittleEndian.PutUint32(rec[namePos:], uint32(int32(1_000_000))) // #nosec G115 -- test fixture
			return rec
		},
		"zero-length name reference": func() []byte {
			rec := valid()
			binary.LittleEndian.PutUint32(rec[namePos+4:], 0)
			return rec
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := parseBulkPageDirRecord(build()); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestParseBulkPageDirBuffer(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	valid := func() []byte {
		return buildBulkPageRecord("a.md", vnodeTypeReg, base, 10, false, true)
	}

	t.Run("decodes several concatenated records", func(t *testing.T) {
		first := buildBulkPageRecord("a.md", vnodeTypeReg, base, 10, false, true)
		second := buildBulkPageRecord("b.md", vnodeTypeReg, base.Add(time.Minute), 20, false, true)
		buf := append(append([]byte{}, first...), second...)
		entries, err := parseBulkPageDirBuffer(buf, 2)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if len(entries) != 2 || entries[0].name != "a.md" || entries[0].size != 10 ||
			entries[1].name != "b.md" || entries[1].size != 20 {
			t.Fatalf("unexpected entries: %+v", entries)
		}
	})

	cases := map[string]func() []byte{
		"record length past the buffer": func() []byte {
			rec := valid()
			binary.LittleEndian.PutUint32(rec[0:], uint32(len(rec)+100))
			return rec
		},
		"record length below header plus returned set": func() []byte {
			rec := valid()
			binary.LittleEndian.PutUint32(rec[0:], uint32(attrRecordHeaderLen+attrReturnedSetLen-1))
			return rec
		},
	}
	for name, build := range cases {
		t.Run(name+" is rejected", func(t *testing.T) {
			if _, err := parseBulkPageDirBuffer(build(), 1); err == nil {
				t.Fatal("expected error")
			}
		})
	}

	t.Run("buffer too short for the declared count is rejected", func(t *testing.T) {
		if _, err := parseBulkPageDirBuffer(valid(), 2); err == nil {
			t.Fatal("expected error")
		}
	})
}

func TestFillUnknownPageDirSizesStopsOnCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	entries := []dirEntryInfo{{name: "link.md", objType: 5}}
	result := fillUnknownPageDirSizes(ctx, t.TempDir(), entries)
	if len(result) != 0 {
		t.Fatalf("expected no entries after cancel, got %d", len(result))
	}
}
