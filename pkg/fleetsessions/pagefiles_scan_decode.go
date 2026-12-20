// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetsessions

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"time"
)

const (
	// attrRecordHeaderLen is the leading uint32 record length getattrlistbulk
	// writes at the start of every entry group.
	attrRecordHeaderLen = 4
	// attrReturnedSetLen is sizeof(attribute_set_t): five attrgroup_t fields.
	attrReturnedSetLen = 20
	// attrRefLen is sizeof(attrreference_t): int32 offset + uint32 length.
	attrRefLen = 8
	// attrObjTypeLen is sizeof(fsobj_type_t).
	attrObjTypeLen = 4
	// attrTimespecLen is sizeof(struct timespec): two int64 fields.
	attrTimespecLen = 16
	// attrOffLen is sizeof(off_t).
	attrOffLen = 8

	// vnodeTypeReg and vnodeTypeDir are the enum vtype values the kernel reports
	// for a regular file and a directory.
	vnodeTypeReg uint32 = 1
	vnodeTypeDir uint32 = 2

	// ATTR_CMN_NAME, ATTR_CMN_OBJTYPE, ATTR_CMN_MODTIME and ATTR_FILE_DATALENGTH
	// from <sys/attr.h>. They are defined here rather than read from x/sys/unix
	// so this untagged parser file compiles on every platform and is unit tested
	// on linux CI.
	attrCMNName        = 0x00000001
	attrCMNObjType     = 0x00000008
	attrCMNModTime     = 0x00000400
	attrFileDataLength = 0x00000200

	// attrDirDataLength is ATTR_DIR_DATALENGTH from <sys/attr.h>. The macOS SDK
	// header defines ATTR_DIR_MOUNTSTATUS = 0x00000004 and ATTR_DIR_DATALENGTH =
	// 0x00000020 (verified against <sys/attr.h> lines 527 and 530); x/sys exposes
	// the ATTR_FILE_* group but not the ATTR_DIR_* group.
	attrDirDataLength = 0x20
)

// dirEntryInfo is one direct child of a page directory as the bulk scan reports
// it: name, vnode type, and the size and modification time of a regular file.
type dirEntryInfo struct {
	name      string
	objType   uint32
	size      int64
	modTime   time.Time
	sizeKnown bool
}

// parseBulkPageDirBuffer decodes count entries from one getattrlistbulk buffer.
func parseBulkPageDirBuffer(buf []byte, count int) ([]dirEntryInfo, error) {
	entries := make([]dirEntryInfo, 0, count)
	offset := 0
	for i := 0; i < count; i++ {
		if offset+attrRecordHeaderLen > len(buf) {
			return nil, errors.New("record truncated header")
		}
		recordLen := int(binary.LittleEndian.Uint32(buf[offset:]))
		if recordLen < attrRecordHeaderLen+attrReturnedSetLen ||
			offset+recordLen > len(buf) {
			return nil, errors.New("record invalid length")
		}
		entry, err := parseBulkPageDirRecord(buf[offset : offset+recordLen])
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
		offset += recordLen
	}
	return entries, nil
}

// parseBulkPageDirRecord decodes one record: length, returned attribute set,
// then the present attributes in kernel order (common, dir, file).
func parseBulkPageDirRecord(record []byte) (dirEntryInfo, error) {
	var entry dirEntryInfo
	if len(record) < attrRecordHeaderLen+attrReturnedSetLen {
		return entry, errors.New("record shorter than returned attribute set")
	}
	returned := record[attrRecordHeaderLen : attrRecordHeaderLen+attrReturnedSetLen]
	commonattr := binary.LittleEndian.Uint32(returned[0:4])
	dirattr := binary.LittleEndian.Uint32(returned[8:12])
	fileattr := binary.LittleEndian.Uint32(returned[12:16])
	required := uint32(attrCMNName | attrCMNObjType | attrCMNModTime)
	if commonattr&required != required {
		return entry, errors.New("record missing required common attributes")
	}
	pos := attrRecordHeaderLen + attrReturnedSetLen

	name, next, err := parseBulkPageDirName(record, pos)
	if err != nil {
		return entry, err
	}
	entry.name = name
	pos = next

	if pos+attrObjTypeLen > len(record) {
		return entry, errors.New("record truncated objtype")
	}
	entry.objType = binary.LittleEndian.Uint32(record[pos:])
	pos += attrObjTypeLen

	modTime, next, err := parseBulkPageDirModTime(record, pos)
	if err != nil {
		return entry, err
	}
	entry.modTime = modTime
	pos = next

	if dirattr&attrDirDataLength != 0 {
		size, next, err := parseBulkPageDirInt64(record, pos)
		if err != nil {
			return entry, err
		}
		entry.size = size
		entry.sizeKnown = true
		pos = next
	}
	if fileattr&attrFileDataLength != 0 {
		size, _, err := parseBulkPageDirInt64(record, pos)
		if err != nil {
			return entry, err
		}
		entry.size = size
		entry.sizeKnown = true
	}
	return entry, nil
}

// parseBulkPageDirName decodes the ATTR_CMN_NAME attrreference and its string.
func parseBulkPageDirName(record []byte, pos int) (string, int, error) {
	if pos+attrRefLen > len(record) {
		return "", pos, errors.New("record truncated name reference")
	}
	rawOffset := binary.LittleEndian.Uint32(record[pos:])
	refOffset := int(int32(rawOffset)) // #nosec G115 -- attrref offset is int32 on the wire
	refLen := int(binary.LittleEndian.Uint32(record[pos+4:]))
	nameStart := pos + refOffset
	if refOffset < 0 || refLen <= 0 || nameStart < 0 || nameStart+refLen > len(record) {
		return "", pos, errors.New("invalid name reference")
	}
	name := record[nameStart : nameStart+refLen]
	if index := bytes.IndexByte(name, 0); index >= 0 {
		name = name[:index]
	}
	return string(name), pos + attrRefLen, nil
}

// parseBulkPageDirModTime decodes the ATTR_CMN_MODTIME timespec.
func parseBulkPageDirModTime(record []byte, pos int) (time.Time, int, error) {
	if pos+attrTimespecLen > len(record) {
		return time.Time{}, pos, errors.New("record truncated modtime")
	}
	rawSec := binary.LittleEndian.Uint64(record[pos:])
	rawNsec := binary.LittleEndian.Uint64(record[pos+8:])
	sec := int64(rawSec)   // #nosec G115 -- timespec seconds are int64 on the wire
	nsec := int64(rawNsec) // #nosec G115 -- timespec nanoseconds are int64 on the wire
	return time.Unix(sec, nsec), pos + attrTimespecLen, nil
}

// parseBulkPageDirInt64 decodes one off_t attribute value.
func parseBulkPageDirInt64(record []byte, pos int) (int64, int, error) {
	if pos+attrOffLen > len(record) {
		return 0, pos, errors.New("record truncated size")
	}
	raw := binary.LittleEndian.Uint64(record[pos:])
	value := int64(raw) // #nosec G115 -- off_t is a signed 64-bit field on the wire
	return value, pos + attrOffLen, nil
}

// fillUnknownPageDirSizes completes entries for which the bulk scan returned no
// size (symlinks and other non-regular, non-directory objects) with a single
// os.Stat, following the symlink like the per-entry path does. A vanished or
// unresolvable entry is skipped, as the per-entry path skips a failed os.Stat.
func fillUnknownPageDirSizes(
	ctx context.Context,
	dir string,
	entries []dirEntryInfo,
) []dirEntryInfo {
	anyUnknown := false
	for _, entry := range entries {
		if !entry.sizeKnown {
			anyUnknown = true
			break
		}
	}
	if !anyUnknown {
		return entries
	}
	result := entries[:0]
	for _, entry := range entries {
		if ctx.Err() != nil {
			return result
		}
		if entry.sizeKnown {
			result = append(result, entry)
			continue
		}
		info, err := os.Stat(filepath.Join(dir, entry.name))
		if err != nil {
			continue
		}
		entry.objType = vnodeTypeReg
		if info.IsDir() {
			entry.objType = vnodeTypeDir
		}
		entry.size = info.Size()
		entry.modTime = info.ModTime()
		entry.sizeKnown = true
		result = append(result, entry)
	}
	return result
}
