//go:build linux

package file

import (
	"encoding/binary"
	"math"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	// x/sys omits FS_IOC_FIEMAP, _IOWR('f', 11, struct fiemap) on amd64 and arm64.
	// https://github.com/torvalds/linux/blob/v7.0/include/uapi/linux/fs.h
	ioctlFiemap      = 0xc020660b
	fiemapHeaderSize = 32
	fiemapExtentSize = 56
	maxExtentPage    = 1024
)

// ReadExtents queries one page of logical data extents intersecting
// [offset, offset+length) using [FIEMAP]. Supply a nonzero length, a range
// whose end fits in uint64, and a limit from 1 to 1024. Holes are omitted.
// Returned extents may extend across either boundary of the requested range.
//
// Each call observes the current layout without forcing data writeback.
// Coordinate writers and allocation changes across calls for a stable layout.
// Call f.Sync first if the query should observe allocations after writeback.
// The file remains caller-owned and its offset is preserved.
//
// The call may block without a deadline. Errors use *os.PathError, preserve
// errno, and return a zero ExtentPage. Invalid ranges, invalid limits, and
// nil or zero files match os.ErrInvalid. A closed file with valid arguments
// matches os.ErrClosed. An invalid kernel result count or final extent
// boundary returns EPROTO.
//
// [FIEMAP]: https://docs.kernel.org/filesystems/fiemap.html
func ReadExtents(f *os.File, offset, length uint64, limit uint32) (ExtentPage, error) {
	invalidFile := f == nil || *f == (os.File{})
	invalidRange := length == 0 || length > math.MaxUint64-offset
	invalidLimit := limit == 0 || limit > maxExtentPage
	if invalidFile || invalidRange || invalidLimit {
		return ExtentPage{}, &os.PathError{Op: "fiemap", Err: os.ErrInvalid}
	}

	// The UAPI places the extent array immediately after the fixed-size header.
	// https://github.com/torvalds/linux/blob/v7.0/include/uapi/linux/fiemap.h
	buffer := make([]byte, fiemapHeaderSize+fiemapExtentSize*limit)
	binary.NativeEndian.PutUint64(buffer[0:8], offset)
	binary.NativeEndian.PutUint64(buffer[8:16], length)
	binary.NativeEndian.PutUint32(buffer[24:28], limit)
	query := func(fd int) error {
		_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), ioctlFiemap, uintptr(unsafe.Pointer(&buffer[0])))
		if errno != 0 {
			return errno
		}
		return nil
	}
	if err := control(f, query); err != nil {
		return ExtentPage{}, &os.PathError{Op: "fiemap", Path: f.Name(), Err: err}
	}

	page, err := decodeExtentPage(buffer, offset, offset+length, limit)
	if err != nil {
		return ExtentPage{}, &os.PathError{Op: "fiemap", Path: f.Name(), Err: err}
	}
	return page, nil
}

// ExtentPage holds one response for the requested logical range.
type ExtentPage struct {
	// Extents contains the logical mappings in kernel order and is caller-owned.
	Extents []Extent
	// NextOffset is zero when the queried range is complete. Otherwise query
	// from NextOffset with the length reduced to keep the original range end.
	// A continuation may return an empty page, for example over a trailing hole.
	NextOffset uint64
}

// Extent describes a logical file mapping reported by FIEMAP.
type Extent struct {
	// Offset is the logical byte offset of the start of the extent.
	Offset uint64
	// Length is the number of bytes in the extent.
	Length uint64
	// Flags holds all flags from the filesystem, including unknown bits.
	Flags ExtentFlags
}

// ExtentFlags is the kernel's FIEMAP extent flag mask.
type ExtentFlags uint32

// ExtentLast marks the final extent of the file or of the queried range,
// depending on the filesystem.
const ExtentLast ExtentFlags = 0x0001

// ExtentUnknown reports that the filesystem could not locate the data.
const ExtentUnknown ExtentFlags = 0x0002

// ExtentDelayedAllocation reports data with no finalized allocation.
const ExtentDelayedAllocation ExtentFlags = 0x0004

// ExtentEncoded reports encoded data, such as compressed or encrypted data.
const ExtentEncoded ExtentFlags = 0x0008

// ExtentEncrypted reports encryption by the filesystem.
const ExtentEncrypted ExtentFlags = 0x0080

// ExtentNotAligned reports that block alignment of offsets and length is uncertain.
const ExtentNotAligned ExtentFlags = 0x0100

// ExtentInline reports data stored inline with filesystem metadata.
const ExtentInline ExtentFlags = 0x0200

// ExtentTail reports data packed into a block with data from other files.
const ExtentTail ExtentFlags = 0x0400

// ExtentUnwritten reports storage the filesystem still maps as unwritten.
// Buffered writes can be readable before writeback updates the mapping.
const ExtentUnwritten ExtentFlags = 0x0800

// ExtentMerged reports that the filesystem combined adjacent mappings.
const ExtentMerged ExtentFlags = 0x1000

// ExtentShared reports storage shared with another file range.
const ExtentShared ExtentFlags = 0x2000

func decodeExtentPage(buffer []byte, offset, end uint64, limit uint32) (ExtentPage, error) {
	count := binary.NativeEndian.Uint32(buffer[20:24])
	if count > limit {
		return ExtentPage{}, unix.EPROTO
	}
	if count == 0 {
		return ExtentPage{}, nil
	}

	extents := make([]Extent, count)
	for i := range extents {
		start := fiemapHeaderSize + i*fiemapExtentSize
		record := buffer[start : start+fiemapExtentSize]
		extents[i] = Extent{
			Offset: binary.NativeEndian.Uint64(record[0:8]),
			Length: binary.NativeEndian.Uint64(record[16:24]),
			Flags:  ExtentFlags(binary.NativeEndian.Uint32(record[40:44])),
		}
	}

	last := extents[len(extents)-1]
	if last.Length == 0 || last.Length > math.MaxUint64-last.Offset {
		return ExtentPage{}, unix.EPROTO
	}
	next := last.Offset + last.Length
	if next <= offset {
		return ExtentPage{}, unix.EPROTO
	}
	if count < limit || last.Flags&ExtentLast != 0 || next >= end {
		return ExtentPage{Extents: extents}, nil
	}
	return ExtentPage{Extents: extents, NextOffset: next}, nil
}
