//go:build linux

// Package file provides bounded Linux file extensions while reusing os.File
// for ownership and ordinary I/O. Prefer os and os.Root for ordinary operations.
//
// Open accepts typed Linux flags for ordinary paths. OpenAt adds a directory
// anchor and openat2 resolution restrictions. Both support unnamed temporary
// files, direct I/O, and synchronous writes. Link and LinkAt publish unnamed
// files by path or relative to a directory.
// Stat and StatAt query statx validity masks, birth time, attributes, mount and
// subvolume identity, direct-I/O alignment, and atomic-write limits.
// StatFS queries space and inode counts and the mount's read-only state.
// EnableVerity protects file contents with fs-verity, and MeasureVerity reads
// the digest that Linux enforces for a protected file.
// WriteAtomicAt writes a direct-I/O record with torn-write protection. Rename
// and RenameAt expose renameat2 replacement, exchange, and whiteout modes.
// Clone creates whole-file reflinks. ReadExtents inspects logical mappings
// in sparse files.
// Fallocate reserves storage and changes file ranges.
// Fadvise and Readahead guide kernel caching. SyncRange controls buffered
// range writeback, Fdatasync synchronizes file data, and SyncFS synchronizes
// the containing filesystem.
// Flock applies whole-file advisory locks. SetRecordLock, WaitRecordLock, and
// QueryRecordLock operate on POSIX or open-file-description byte-range locks.
// Filesystem and security policy can
// still reject individual operations.
//
// Input files are borrowed only during each call and remain caller-owned.
// Concurrent Close is safe: each syscall pins its input descriptors or returns
// an error matching os.ErrClosed. Calls may block in the kernel; no deadline
// or context cancellation is promised. Sequences are not transactions.
// Errors preserve errno identity through os.PathError or os.LinkError.
//
// Only OpenAt enforces resolution restrictions, and only for that lookup.
// StatAt, LinkAt, and RenameAt use ordinary Linux path resolution. Paths can
// escape their starting directories. An open file does not freeze its contents,
// metadata, or directory entries.
package file
