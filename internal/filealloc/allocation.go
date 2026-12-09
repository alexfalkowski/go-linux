//go:build linux

// Package filealloc validates file allocation requests for both submission paths.
package filealloc

import (
	"math"
	"os"

	"golang.org/x/sys/unix"
)

// Validate checks the supported fallocate mode combinations and signed byte range.
func Validate(mode uint32, offset, length int64) error {
	switch mode {
	case unix.FALLOC_FL_ALLOCATE_RANGE, unix.FALLOC_FL_KEEP_SIZE,
		unix.FALLOC_FL_PUNCH_HOLE | unix.FALLOC_FL_KEEP_SIZE,
		unix.FALLOC_FL_ZERO_RANGE, unix.FALLOC_FL_ZERO_RANGE | unix.FALLOC_FL_KEEP_SIZE,
		unix.FALLOC_FL_COLLAPSE_RANGE, unix.FALLOC_FL_INSERT_RANGE,
		unix.FALLOC_FL_UNSHARE_RANGE, unix.FALLOC_FL_UNSHARE_RANGE | unix.FALLOC_FL_KEEP_SIZE,
		unix.FALLOC_FL_WRITE_ZEROES:
	default:
		return os.ErrInvalid
	}
	if offset < 0 || length <= 0 {
		return os.ErrInvalid
	}
	if offset > math.MaxInt64-length {
		return unix.EFBIG
	}
	return nil
}
