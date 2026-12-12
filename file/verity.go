//go:build linux

package file

import (
	"crypto/sha512"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// VerityAlgorithm identifies the hash used for a Linux fs-verity digest.
type VerityAlgorithm uint16

// VeritySHA256 identifies SHA-256.
const VeritySHA256 VerityAlgorithm = unix.FS_VERITY_HASH_ALG_SHA256

// VeritySHA512 identifies SHA-512.
const VeritySHA512 VerityAlgorithm = unix.FS_VERITY_HASH_ALG_SHA512

// VerityDigest holds the measured digest of an fs-verity file.
type VerityDigest struct {
	// Bytes holds the digest, owned by the caller.
	Bytes []byte
	// Algorithm is the hash algorithm reported by Linux.
	Algorithm VerityAlgorithm
}

// EnableVerity permanently enables [fs-verity] on a regular file using
// unsalted SHA-256 and 4096-byte Merkle tree blocks. The filesystem and kernel
// must support those parameters and permit enablement without a built-in
// signature. Open f read-only, close all writable handles and mappings first,
// and ensure the caller has write permission on the file. After enablement,
// Linux verifies reads and prevents opening the file for writing or truncation.
//
// The file remains caller-owned and its offset is preserved. Building the
// Merkle tree may block without a deadline. Errors use *os.PathError and
// preserve errno, including EEXIST when protection is already enabled.
// A nil or zero file matches os.ErrInvalid and a closed file matches os.ErrClosed.
//
// [fs-verity]: https://docs.kernel.org/filesystems/fsverity.html#fs-ioc-enable-verity
func EnableVerity(f *os.File) error {
	if f == nil || *f == (os.File{}) {
		return &os.PathError{Op: "enable-verity", Err: os.ErrInvalid}
	}

	args := unix.FsverityEnableArg{Version: 1, Hash_algorithm: unix.FS_VERITY_HASH_ALG_SHA256, Block_size: 4096}
	enable := func(fd int) error {
		_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), unix.FS_IOC_ENABLE_VERITY, uintptr(unsafe.Pointer(&args)))
		if errno != 0 {
			return errno
		}
		return nil
	}
	if err := control(f, enable); err != nil {
		return &os.PathError{Op: "enable-verity", Path: f.Name(), Err: err}
	}
	return nil
}

// MeasureVerity retrieves the [fs-verity file digest] from a readable handle.
// With a filesystem trusted to enforce fs-verity, compare both the algorithm
// and digest bytes with trusted metadata to authenticate the file. The file
// digest covers a descriptor that includes the Merkle tree root and file size.
//
// The file remains caller-owned and its offset is preserved. Errors use
// *os.PathError, preserve errno, and return a zero VerityDigest. On a filesystem
// with verity support, an unprotected file returns ENODATA. A nil or zero file
// matches os.ErrInvalid and a closed file matches os.ErrClosed. A returned
// algorithm of zero or digest length outside 1 to 64 bytes returns EPROTO.
//
// [fs-verity file digest]: https://docs.kernel.org/filesystems/fsverity.html#fs-ioc-measure-verity
func MeasureVerity(f *os.File) (VerityDigest, error) {
	if f == nil || *f == (os.File{}) {
		return VerityDigest{}, &os.PathError{Op: "measure-verity", Err: os.ErrInvalid}
	}

	// The UAPI appends the digest bytes directly after the header.
	var result struct {
		header unix.FsverityDigest
		digest [sha512.Size]byte
	}
	result.header.Size = uint16(len(result.digest))
	measure := func(fd int) error {
		_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), unix.FS_IOC_MEASURE_VERITY, uintptr(unsafe.Pointer(&result)))
		if errno != 0 {
			return errno
		}
		return nil
	}
	if err := control(f, measure); err != nil {
		return VerityDigest{}, &os.PathError{Op: "measure-verity", Path: f.Name(), Err: err}
	}

	algorithm := VerityAlgorithm(result.header.Algorithm)
	size := result.header.Size
	if algorithm == 0 || size == 0 || size > uint16(len(result.digest)) {
		return VerityDigest{}, &os.PathError{Op: "measure-verity", Path: f.Name(), Err: unix.EPROTO}
	}
	return VerityDigest{Algorithm: algorithm, Bytes: result.digest[:size:size]}, nil
}
