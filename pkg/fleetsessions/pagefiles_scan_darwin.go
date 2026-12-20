// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build darwin

package fleetsessions

import (
	"context"
	"errors"
	"sort"
	"unsafe"

	"golang.org/x/sys/unix"
)

// bulkScanBufferSize holds well over a thousand of the small records this scan
// requests, so a large page directory takes only a handful of syscalls.
const bulkScanBufferSize = 64 * 1024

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
func bulkListPageDir(ctx context.Context, dir string) ([]dirEntryInfo, error) {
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
		Fileattr: attrFileDataLength,
	}
	buf := make([]byte, bulkScanBufferSize)
	var entries []dirEntryInfo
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
		batch, err := parseBulkPageDirBuffer(buf, int(count))
		if err != nil {
			return nil, err
		}
		entries = append(entries, batch...)
	}

	filled := fillUnknownPageDirSizes(ctx, dir, entries)
	sort.Slice(filled, func(i, j int) bool { return filled[i].name < filled[j].name })
	return filled, nil
}
