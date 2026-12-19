// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build darwin

package fleetsessions

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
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

	// attrDirDataLength is ATTR_DIR_DATALENGTH from <sys/attr.h> (0x20); x/sys
	// exposes the ATTR_FILE_* group but not the ATTR_DIR_* group.
	attrDirDataLength = 0x20

	// bulkScanBufferSize holds well over a thousand of the small records this
	// scan requests, so a large page directory takes only a handful of syscalls.
	bulkScanBufferSize = 64 * 1024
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

// bulkListPageDir reads every direct child of dir with getattrlistbulk.
//
// It asks for ATTR_CMN_RETURNED_ATTRS | ATTR_CMN_NAME | ATTR_CMN_OBJTYPE |
// ATTR_CMN_MODTIME in commonattr, ATTR_DIR_DATALENGTH in dirattr and
// ATTR_FILE_DATALENGTH in fileattr. macOS has no ATTR_CMN_FILESIZE; the size
// attribute is ATTR_FILE_DATALENGTH (files) / ATTR_DIR_DATALENGTH
// (directories). Each record is parsed against the returned-attributes bitmap
// because the kernel omits attributes that do not apply to an entry's type.
//
// A non-regular entry (a symlink, a fifo) carries no size from this scan; the
// caller resolves it with os.Stat, which follows a symlinked page to the file
// readStamped opens — the same behaviour the per-entry path has.
func bulkListPageDir(dir string) ([]dirEntryInfo, error) {
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = unix.Close(fd) }()

	attrList := unix.Attrlist{
		Bitmapcount: unix.ATTR_BIT_MAP_COUNT,
		Commonattr: unix.ATTR_CMN_RETURNED_ATTRS |
			unix.ATTR_CMN_NAME |
			unix.ATTR_CMN_OBJTYPE |
			unix.ATTR_CMN_MODTIME,
		Dirattr:  attrDirDataLength,
		Fileattr: unix.ATTR_FILE_DATALENGTH,
	}
	buf := make([]byte, bulkScanBufferSize)
	var entries []dirEntryInfo
	for {
		count, _, errno := unix.Syscall6(
			unix.SYS_GETATTRLISTBULK,
			uintptr(fd),
			uintptr(unsafe.Pointer(&attrList)),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
			0,
			0,
		)
		if errno == unix.EINTR {
			continue
		}
		if errno != 0 {
			return nil, errors.New("getattrlistbulk failed for " + dir + ": " + errno.Error())
		}
		if count == 0 {
			break
		}
		batch, err := parseBulkPageDirBuffer(buf, int(count))
		if err != nil {
			return nil, err
		}
		entries = append(entries, batch...)
	}

	filled := fillUnknownPageDirSizes(dir, entries)
	sort.Slice(filled, func(i, j int) bool { return filled[i].name < filled[j].name })
	return filled, nil
}

// fillUnknownPageDirSizes completes entries for which the bulk scan returned no
// size (symlinks and other non-regular, non-directory objects) with a single
// os.Stat, following the symlink like the per-entry path does. A vanished or
// unresolvable entry is skipped, as the per-entry path skips a failed os.Stat.
func fillUnknownPageDirSizes(dir string, entries []dirEntryInfo) []dirEntryInfo {
	result := make([]dirEntryInfo, 0, len(entries))
	for _, entry := range entries {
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
	required := uint32(unix.ATTR_CMN_NAME | unix.ATTR_CMN_OBJTYPE | unix.ATTR_CMN_MODTIME)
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
	if fileattr&unix.ATTR_FILE_DATALENGTH != 0 {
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
