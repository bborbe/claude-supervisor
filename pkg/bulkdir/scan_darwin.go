// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build darwin

package bulkdir

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/unix"
)

// bulkScanBufferSize holds well over a thousand of the small records this scan
// requests, so a large directory takes only a handful of syscalls.
const bulkScanBufferSize = 64 * 1024

// bulkScanDirPlatform reads every direct child of dir with getattrlistbulk.
//
// It asks for ATTR_CMN_RETURNED_ATTRS | ATTR_CMN_NAME | ATTR_CMN_OBJTYPE |
// ATTR_CMN_MODTIME in commonattr, ATTR_DIR_DATALENGTH in dirattr and
// ATTR_FILE_DATALENGTH in fileattr. macOS has no ATTR_CMN_FILESIZE; the size
// attribute is ATTR_FILE_DATALENGTH (files) / ATTR_DIR_DATALENGTH
// (directories). Each record is parsed against the returned-attributes bitmap
// because the kernel omits attributes that do not apply to an entry's type.
//
// An entry whose record carries no size attribute (a symlink, a fifo) is
// completed with one os.Lstat, so the result matches the per-entry fallback's
// lstat semantics exactly.
func bulkScanDirPlatform(ctx context.Context, dir string) ([]Entry, error) {
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, errors.New("open " + dir + " failed: " + err.Error())
	}
	defer func() { _ = unix.Close(fd) }()

	attrList := unix.Attrlist{
		Bitmapcount: unix.ATTR_BIT_MAP_COUNT,
		Commonattr: unix.ATTR_CMN_RETURNED_ATTRS |
			unix.ATTR_CMN_NAME |
			unix.ATTR_CMN_OBJTYPE |
			unix.ATTR_CMN_MODTIME,
		Dirattr:  attrDirDataLength,
		Fileattr: attrFileDataLength,
	}
	buf := make([]byte, bulkScanBufferSize)
	var entries []Entry
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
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
		batch, err := parseBulkBuffer(buf, int(count))
		if err != nil {
			return nil, err
		}
		entries = append(entries, batch...)
	}

	filled := fillUnknownSizes(ctx, dir, entries)
	sortEntries(filled)
	return filled, nil
}

// fillUnknownSizes completes entries for which the bulk scan returned no size
// (symlinks and other non-regular, non-directory objects) with a single
// os.Lstat, so the result matches the per-entry fallback. A vanished entry is
// skipped, as the fallback skips a failed Info.
func fillUnknownSizes(ctx context.Context, dir string, entries []Entry) []Entry {
	anyUnknown := false
	for _, entry := range entries {
		if !entry.SizeKnown {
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
		if entry.SizeKnown {
			result = append(result, entry)
			continue
		}
		info, err := os.Lstat(filepath.Join(dir, entry.Name))
		if err != nil {
			continue
		}
		entry.IsDir = info.IsDir()
		entry.IsRegular = info.Mode().IsRegular()
		entry.Size = info.Size()
		entry.ModTime = info.ModTime()
		entry.SizeKnown = true
		result = append(result, entry)
	}
	return result
}
