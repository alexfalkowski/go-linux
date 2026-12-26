# file design decisions

Part of the [accepted-design index](../accepted-design.md).

The [usage guide](../../file.md) owns operations and caller examples; [verification](../../verification.md) owns execution evidence and source-reviewed limits.

## Extend standard files without another owner

`os.File` already supplies ordinary I/O and lifetime management. `os.Root` supplies common confined filesystem operations, but not the complete openat2 resolution controls, statx validity/attribute masks, or rename exchange/no-replace modes. This package adds those operations while borrowing and returning standard files. A new file owner or filesystem abstraction would duplicate existing Go behavior without improving these contracts.

## Preserve the requested kernel operation

OpenAt passes names unchanged. Cleaning a path in userspace can change symlink/parent traversal or trailing-slash semantics; retrying without a restriction could violate the caller's security policy. Cached lookup failure remains observable for the same reason. Only OpenAt supplies lookup restrictions. StatAt, Link, LinkAt, Rename, and RenameAt use ordinary path resolution.

Link and Rename pass AT_FDCWD to linkat and renameat2 so callers can use ordinary paths without opening extra directories. Link still takes the source by handle so it can publish an unnamed inode. LinkAt and RenameAt keep explicit directory anchors. Both rename forms use one renameat2 operation to preserve atomic replacement and exchange.

Borrowed descriptors are pinned for the syscall rather than duplicated and retained. Nested lifetime references permit RenameAt to use the same anchor twice without introducing lock-order synchronization. This protects identity against concurrent close but does not interrupt blocking filesystem work. See [the private borrowing boundary](../../../file/control.go).

Unnamed creation and direct and synchronous I/O use the existing openat2 binding so callers can select those kernel flags with the same lookup restrictions. Publishing uses the maintained linkat binding with AT_EMPTY_PATH. Linux 7.0 checks open-time credentials or capability against the source handle, so publication can use that handle directly without a procfs path dependency. Direct-I/O alignment stays with the filesystem and the caller's buffer allocation. [Linux 7.0 open implementation](https://github.com/torvalds/linux/blob/v7.0/fs/open.c) · [Linux 7.0 link implementation](https://github.com/torvalds/linux/blob/v7.0/fs/namei.c)

Whiteout renames extend the existing single-syscall modes to support layer updates. The kernel can create the marker in the same operation, including when the caller prohibits replacement. Creating a device node separately would leave an observable interval between operations and apply a different permission check. [Linux 7.0 XFS rename implementation](https://github.com/torvalds/linux/blob/v7.0/fs/xfs/xfs_inode.c)

Fallocate uses the maintained x/sys binding with the same lifetime protection. One typed mode represents the kernel operation and its permitted size modifier, so a caller can reserve log capacity without inadvertently growing the visible log. The wrapper checks mode combinations and signed range arithmetic before borrowing. It leaves alignment and file-state checks to the filesystem, where the relevant allocation units and EOF are known. Forwarding one request preserves distinctions such as storage reserved by zero-range and storage released by hole punching. [Linux 7.0 VFS implementation](https://github.com/torvalds/linux/blob/v7.0/fs/open.c)

WriteAtomicAt forwards one buffer using `pwritev2` with `RWF_ATOMIC`. `RWF_NOAPPEND` keeps the supplied offset authoritative without changing the descriptor's shared flags. Linux validates the inode's direct-I/O and atomic-write constraints against the write itself. The caller chooses the buffer alignment and synchronization policy. Keeping one syscall preserves the boundary of the protected record. [Linux 7.0 write validation](https://github.com/torvalds/linux/blob/v7.0/fs/read_write.c) · [Linux 7.0 write flags](https://github.com/torvalds/linux/blob/v7.0/include/linux/fs.h)

Clone borrows both files and uses the maintained FICLONE binding once. The kernel handles extent sharing and returns its own access and filesystem errors. Callers choose how to prepare the destination and whether to fall back to a byte copy. [Linux FICLONE manual](https://man7.org/linux/man-pages/man2/FICLONERANGE.2const.html)

ReadExtents uses one bounded FIEMAP request on a borrowed descriptor. FIEMAP preserves the file position and reports allocation states such as shared and unwritten extents. Pages expose logical byte ranges and retain the kernel's flag bits. The caller sets the page size, coordinates writers for a stable scan, and requests synchronization before querying when needed. [Linux FIEMAP documentation](https://docs.kernel.org/filesystems/fiemap.html)

Reflink unsharing uses the same allocation operation and size modifier. Rewriting bytes in userspace would trigger ordinary writes, with their own failure and concurrency behavior. Letting the filesystem copy shared extents preserves its allocation rules and leaves support errors visible to the caller. [Linux 7.0 XFS implementation](https://github.com/torvalds/linux/blob/v7.0/fs/xfs/xfs_file.c)

Write-zeroes uses the same binding with its own exclusive allocation mode. Ext4 prepares written mappings for subsequent overwrites. Ordinary zero-range can leave unwritten extents that require conversion on the next write. Forwarding the mode directly preserves backing-device errors and lets the filesystem handle partial blocks. [Linux 7.0 ext4 implementation](https://github.com/torvalds/linux/blob/v7.0/fs/ext4/extents.c)

Access advice and readahead keep their distinct kernel contracts. Readahead requires readable access and kernel support for advance reads on the underlying file. Linux checks those prerequisites before using its advice machinery. Using the dedicated syscall preserves that validation and its errno. The other operations use the maintained x/sys bindings, while readahead uses the x/sys syscall number for the supported native ABIs. [Linux 7.0 readahead implementation](https://github.com/torvalds/linux/blob/v7.0/mm/readahead.c)

Data synchronization and filesystem-wide synchronization have separate entry points so the scope of a write-ahead log flush or filesystem checkpoint is explicit. Filesystem-wide synchronization can surface errors involving other open files on the same filesystem. The standard library's `File.Sync` remains the full file synchronization operation. [Linux 7.0 synchronization implementation](https://github.com/torvalds/linux/blob/v7.0/fs/sync.c)

Buffered writers use `SyncRange` to schedule writeback before their commit barrier. It borrows the descriptor for one `sync_file_range` call with explicit write and wait flags. The caller chooses filesystem fallback and the durability operation because the range request only manages page-cache data. [Linux 7.0 range writeback implementation](https://github.com/torvalds/linux/blob/v7.0/fs/sync.c#L211-L277)

StatFS observes the filesystem through one borrowed descriptor and one fstatfs call. Retaining both block sizes and the kernel counters lets a collector distinguish reserved space and convert counts using the fragment size. The caller chooses the byte representation and allocation policy. The typed flag mask preserves unknown bits. IsReadOnly tests ST_RDONLY in that observation independently of the descriptor's access mode. [Linux 7.0 statfs implementation](https://github.com/torvalds/linux/blob/v7.0/fs/statfs.c)

EnableVerity makes the permanent file state change explicit. It uses unsalted SHA-256 with 4096-byte blocks, matching the container storage artifact workflow. MeasureVerity reads the kernel's digest algorithm and bytes, including SHA-512 for files protected by other tools. Each operation uses one ioctl through the borrowed file. Callers choose a trusted source for the expected digest and compare it before reading the artifact. [Linux fs-verity API](https://docs.kernel.org/filesystems/fsverity.html#user-api) · [Container storage workflow](https://github.com/containers/storage/blob/main/pkg/chunked/storage_linux.go#L749-L817)

Whole-file locks borrow the caller's file for a single `flock` request through the maintained x/sys binding. Keeping a private duplicate would extend the open file description's lifetime and could keep a lock alive after the caller closes their file. Forwarding conversion as one request preserves the kernel's contention and failure behavior. Blocking acquisition uses the kernel's wait semantics. [Linux 7.0 locking implementation](https://github.com/torvalds/linux/blob/v7.0/fs/locks.c)

Record locks use the maintained `FcntlFlock` binding with an explicit ownership choice on every operation. Borrowing the original descriptor preserves both the POSIX rule for closing any descriptor on the inode and the OFD rule for closing the last reference. Resolving signed ranges in the kernel avoids a separate seek or size lookup that would race with another operation. Querying and acquisition stay separate because a conflict observation cannot reserve the range. [Linux 7.0 locking implementation](https://github.com/torvalds/linux/blob/v7.0/fs/locks.c)

## Keep metadata validity separate from values

Metadata retains Linux's returned field mask and attribute-support mask. An unsupported field cannot be inferred from a zero value, and a single query is not an atomic snapshot. Unsigned Linux sizes and identifiers retain their ranges, while mode bits and valid timestamps convert to Go representations. Unknown output bits survive inspection; unknown input bits are rejected rather than silently ignored.

The maintained x/sys bindings own syscall and ABI layouts. The missing RESOLVE_CACHED constant is defined locally from the versioned UAPI. [Linux 7.0 openat2 header](https://github.com/torvalds/linux/blob/v7.0/include/uapi/linux/openat2.h)

Extended statx observations retain the kernel's widths, optional-field bits, and raw limit values. A caller can distinguish an unavailable query result from a reported zero, including Linux's zero optimized limit on an inode that supports atomic writes. Separate read alignment remains independently valid so filesystems can report a weaker constraint for reads. [Linux 7.0 statx header](https://github.com/torvalds/linux/blob/v7.0/include/uapi/linux/stat.h)
