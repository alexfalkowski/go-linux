# 📁 file

`github.com/alexfalkowski/go-linux/v7/file` adds Linux open, metadata, filesystem capacity, fs-verity, protected writes, linking and rename, reflink, extent inspection, allocation, access advice, synchronization, and locking controls to standard `*os.File` handles. Use `os` and `os.Root` for ordinary file operations. See the [support policy](support.md) for kernel and Go requirements. Filesystem support and security policy can vary by operation.

## Good for

Use it for controlled path lookup, extended metadata inspection, atomic file replacement or exchange, and preallocating log segments. [GNU mv's exchange mode](https://www.gnu.org/software/coreutils/manual/coreutils.html#mv-invocation) demonstrates swapping two existing entries atomically on supporting filesystems.

## Choose a path or a directory

`Open`, `Link`, and `Rename` resolve relative names from the current working directory. Use `OpenAt`, `LinkAt`, and `RenameAt` with open directories to keep lookups relative to those directories even if they move. Only `OpenAt` offers lookup restrictions.

To migrate existing directory-relative calls, change the function name and keep the arguments in the same order.

| Previous call | Directory-relative call |
| --- | --- |
| `file.Open(dir, name, options)` | `file.OpenAt(dir, name, options)` |
| `file.Link(source, dir, name)` | `file.LinkAt(source, dir, name)` |
| `file.Rename(oldDir, oldName, newDir, newName, mode)` | `file.RenameAt(oldDir, oldName, newDir, newName, mode)` |

## Open a file by path

Use `file.Open(name, flags, perm)` like `os.OpenFile` with typed Linux flags. For example, `file.Open("events.log", file.Create|file.WriteOnly|file.Append|file.DataSync, 0o600)` opens a log in the current working directory and requests data synchronization on each write. Absolute paths start at the filesystem root. Close the returned `*os.File` after use.

Zero flags open read-only. `Create` and `TempFile` use `perm` before umask and filesystem policy. Other opens ignore it. Use `file.OpenAt` when you need a fixed directory anchor or lookup restrictions.

## Restricted opening

Open an anchor with `os.Open`, then borrow it for one restricted lookup:

```go
dir, err := os.Open("/srv/app")
if err != nil {
    return err
}
defer dir.Close()

config, err := file.OpenAt(dir, "config.json", file.OpenOptions{
    Resolve: file.Beneath | file.NoSymlinks | file.NoXDev,
})
if err != nil {
    return err
}
defer config.Close()
```

The result is an ordinary owned `*os.File`, ready for standard I/O or composition with `mmap.Map`. Close it independently of the borrowed directory. This is the deliberate standard-file boundary for this package; descriptor borrowing and Linux calls are handled internally. The [executable examples](../file/example_test.go) include complete setup and error handling.

`OpenOptions{}` opens read-only with ordinary Linux resolution. Zero does not confine the lookup. `Beneath` rejects absolute names and escapes above the anchor; `InRoot` instead interprets absolute names, absolute symlinks, and parent traversal relative to that anchor for the duration of the lookup. They cannot be combined. `NoSymlinks` rejects traversal through any symlink, while the `NoFollow` open flag affects only the last component. `NoMagicLinks` excludes procfs-style magic-link traversal; request it explicitly with `Beneath` or `InRoot` if required. `NoXDev` rejects mount-point crossings, including bind mounts. `Cached` returns EAGAIN when lookup needs uncached work. No restriction is removed on retry, and the package performs no automatic retry.

`Create` and `TempFile` use `Perm` in Go `os.FileMode` representation, including Go's setuid, setgid, and sticky constants. Umask and filesystem policy still apply. Set `Perm` to zero for other opens. All descriptors are atomically close-on-exec. A `Path` handle permits metadata and directory anchoring. Combine `Path|NoFollow` to open a final symlink itself, including under `NoSymlinks` or `NoMagicLinks`.

Names pass to Linux unchanged. Trailing slashes, empty names, symlink expansion, and `..` keep kernel semantics. A live nonnil anchor is required even when an absolute path would ignore it. Blocking opens of special files can occupy an OS thread; closing the anchor does not cancel the call. The returned `os.File` retains standard I/O behavior, including that regular files do not support deadlines and a blocking special-file handle may lack runtime polling.

## Unnamed temporary files

Stage a manifest or backup in its destination filesystem before exposing a name. For example, create a draft with `file.Open(".", file.TempFile|file.WriteOnly, 0o600)`, write its contents, then call `file.Link(draft, "manifest")`. Close the draft after use, including when publication fails.

To publish relative to an open directory, create the draft with `file.OpenAt(dir, ".", file.OpenOptions{Flags: file.TempFile | file.WriteOnly, Perm: 0o600, Resolve: file.Beneath})`. For `TempFile`, the path names the directory in which to allocate the inode. Use either `WriteOnly` or `ReadWrite` and supply the intended permissions.

Write through the returned file, then call `file.LinkAt(draft, dir, "manifest")`. A live directory is required even for an absolute destination.

Both forms fail with EEXIST if the name already exists. The destination uses ordinary path resolution on the same mount as the source. Linux checks the open-time credentials of the source or `CAP_DAC_READ_SEARCH`, along with destination permissions and hard-link policy. A linked entry survives closing the file. Closing the last reference to an unpublished inode discards it; add `Exclusive` to create a scratch file that cannot be published. If crash durability matters, synchronize the file and the containing directory at the appropriate steps. [Executable publication example](../file/example_test.go) · [Linux 7.0 link implementation](https://github.com/torvalds/linux/blob/v7.0/fs/namei.c)

## Direct and synchronous I/O

Add `Direct` to request `O_DIRECT` for a storage file. Query the open file with `Stat` and allocate buffers using the reported address, offset, and segment-length alignments. Check the read-specific alignment when Linux supplies one. Ordinary Go byte slices provide no filesystem-specific alignment guarantee. A misaligned operation can fail with EINVAL or use buffered I/O, depending on the filesystem and kernel. Coordinate access if the same file also has buffered I/O or mappings. [Linux open documentation](https://man7.org/linux/man-pages/man2/open.2.html)

Add `DataSync` for a journal whose writes must synchronize data and the metadata needed to retrieve it. Add `Sync` when writes must also synchronize other associated file metadata. These flags apply to each write. Use `File.Sync` or `Fdatasync` for an explicit flush and synchronize the containing directory separately when its entry needs to persist. [Executable journal example](../file/example_test.go)

### Torn-write protection

To overwrite a fixed-size journal record, open the segment with `file.Direct|file.ReadWrite` and add `file.DataSync` if every successful write must reach storage before returning. Query `file.Stat(segment, file.MaskAtomicWrite|file.MaskDirectIOAlignment)` and check the returned mask bits and nonzero limits. Allocate an address-aligned buffer whose size is a power of two within the atomic-write limits and meets the direct-I/O length alignment. Choose a file offset that is a multiple of both the buffer length and the reported direct-I/O offset alignment.

Call `file.WriteAtomicAt(segment, record, offset)` and check the byte count and error. Linux applies torn-write protection to the requested range in one write. The call borrows the file, keeps its current position, and uses the given offset even on an append descriptor. Filesystem and alignment errors retain their errno. A short result reports `io.ErrShortWrite` without sending a second write. Use synchronous I/O or an explicit flush for durability. [XFS journal-record scenario](../mount/file_controls_test.go) · [Linux pwritev2 documentation](https://man7.org/linux/man-pages/man2/pwritev2.2.html)

## Extended metadata

`Stat(opened, file.MaskBasic|file.MaskBirthTime|file.MaskMountID)` observes the open inode, including after unlink. `StatAt(dir, name, file.StatOptions{...})` resolves a name relative to a borrowed directory. Set `Flags` to `file.StatNoFollow` to query the symlink itself, `file.StatNoAutomount` to suppress a final automount, or their bitwise combination. Set `Sync` to SyncDefault, SyncForce, or SyncDont. An empty name observes the handle itself, permitting explicit synchronization of an open file.

`Metadata.Mask` is the validity mask supplied by Linux. A requested field may be unavailable, and unrequested fields may be present. Check the returned bit rather than testing a field for zero. `MaskBasic` includes type, permission mode, link count, UID/GID, access/modification/status-change times, inode, size, and allocated 512-byte blocks. Birth time is filesystem-dependent. Times are UTC `time.Time` values; an unavailable timestamp is the zero Go time. Mode uses Go bits, and Linux unsigned size/identifier ranges are retained.

`MaskMountID` requests the reusable ID used in procfs mountinfo; `MaskUniqueMountID` requests the system-lifetime nonreused identity. They share `Metadata.MountID`, and the returned mask identifies the kind. Linux prefers the unique kind if both are requested. `AttributesMask` separately identifies the meaningful bits of `Attributes`: an unset unsupported bit does not establish a false attribute. Unknown output mask and attribute bits are preserved. BlockSize and the containing DeviceMajor/DeviceMinor are always supplied; RdevMajor/RdevMinor apply to device inodes.

For direct I/O, request `MaskDirectIOAlignment|MaskDirectIOReadAlignment`. The first bit validates `DirectIOMemoryAlignment` for buffer addresses and `DirectIOOffsetAlignment` for file offsets and I/O segment lengths, both in bytes. Valid zero values indicate that direct I/O is unsupported for the file. A valid, nonzero `DirectIOReadOffsetAlignment` supplies a separate offset and segment-length alignment for reads. Otherwise, use the general offset alignment for reads when available. The memory alignment applies to both reads and writes.

For backup traversal, request `MaskSubvolumeID` and use `SubvolumeID` to identify the containing subvolume on that filesystem. Filesystems without subvolume metadata omit the bit.

For [protected direct writes](#torn-write-protection), request `MaskAtomicWrite`. A returned bit validates the minimum and maximum write sizes in bytes, the optimized maximum size, and the maximum number of I/O vectors for one write. A valid zero minimum means the file does not support atomic writes. When atomic writes are supported, a zero optimized maximum means the ordinary maximum is the optimized limit. Check `AttributesMask&file.AtomicWrite` before interpreting the separate `Attributes&file.AtomicWrite` capability bit.

`StatAt` uses ordinary Linux resolution and permits escapes, intermediate symlinks, and mount crossings. For a constrained lookup, call `OpenAt` with the required restrictions and then `Stat` on its result. Metadata fields can reflect different instants during concurrent mutation; neither one query nor multiple queries promise an atomic snapshot.

Use keyed `file.Metadata` literals in tests or adapters. Positional literals written before the extended fields were added require conversion to keyed literals.

## Filesystem capacity

Call `file.StatFS(dir)` to read space and inode counts and mount flags for the filesystem containing an open directory. You can also use a regular file or a `file.Path` handle. The operation borrows the handle and leaves its offset unchanged.

```go
stats, err := file.StatFS(dir)
if err != nil {
    return err
}
fmt.Println("Read-only mount", stats.IsReadOnly())
```

`stats.IsReadOnly()` tests `file.FilesystemReadOnly` (`ST_RDONLY`) in `stats.Flags`. It reports the mount state observed by the same `fstatfs` call. Opening a file with `file.ReadOnly` selects the handle's access mode independently. A writable mount can still deny a write. The `file.FilesystemFlags` mask retains unknown bits.

If you construct `file.FilesystemStats` in tests or adapters, use keyed literals. Older positional literals need updating for the added `Flags` field. Include the reported flags when comparing whole results.

`Blocks` is total capacity in data blocks. `FreeBlocks` includes free blocks reserved for privileged users, and `AvailableBlocks` reports the free blocks available to unprivileged users. Multiply a block count by `FragmentSize` to get bytes after checking that the size is positive and that the product fits. `BlockSize` is the optimal I/O transfer size in bytes. `Inodes` and `FreeInodes` are counts supplied by the filesystem. The reported values can change before a subsequent write. [Executable example](../file/example_test.go) · [Linux statfs(2)](https://man7.org/linux/man-pages/man2/statfs.2.html)

For selected mount points, open `/proc` with `procfs.Open`, call `Self` on the view, and enumerate the process's mounts with [`Mounts`](procfs.md#inspect-descriptors-mappings-and-mounts). The list can be incomplete if a record is malformed. Open each selected path in the same mount namespace and request `file.MaskMountID` on that handle. Skip the sample if Linux omits the bit or reports a different ID. Read capacity from the same handle and close it before moving to the next mount. Mount IDs can be reused, and the identity and capacity calls observe different instants. See the [selected-mount capacity example](../file/example_test.go) and its [tmpfs scenario](../file/filesystem_test.go).

## File integrity with fs-verity

After writing an artifact, close its writable handles and unmap any writable
mappings. Reopen the artifact read-only and call `file.EnableVerity` before
publishing it. The caller needs write permission on the file. Enablement uses
unsalted SHA-256 with 4096-byte Merkle tree blocks and requires a filesystem and
kernel policy that support those parameters and unsigned enablement. Building
the tree can block. Linux checks subsequent reads and permanently prevents
changes to the contents. The file can still be renamed or removed.

When consuming a published artifact, compare the measured algorithm and bytes
with the values from a trusted manifest. Authenticate artifacts on a filesystem
you trust to enforce fs-verity. Continue reading through the handle whose digest
you measured.

```go
digest, err := file.MeasureVerity(artifact)
if err != nil {
    return err
}
if digest.Algorithm != expectedAlgorithm || !bytes.Equal(digest.Bytes, expectedDigest) {
    return errors.New("artifact fs-verity digest mismatch")
}
```

Measurement uses the digest Linux enforces, which includes the Merkle tree root
and file size. A supporting filesystem returns ENODATA for an unprotected file.
Enablement returns EEXIST for an already protected file. Both operations borrow
the handle, preserve its offset, and return native errors such as ENOTTY or
EOPNOTSUPP when the operation is unavailable. [Linux fs-verity API](https://docs.kernel.org/filesystems/fsverity.html#user-api)

## Rename modes

Use `file.Rename("pending", "active", file.NoReplace)` to publish a file without overwriting an existing entry. Use `file.RenameAt(oldDir, oldName, newDir, newName, mode)` to choose the two directories independently.

Both forms accept one named mode. `Replace` is the zero value. `NoReplace` fails with EEXIST for an existing destination, including a dangling symlink. `Exchange` requires both entries and atomically swaps them, even when their types differ. Final symlinks are moved themselves.

When managing an overlay's writable layer, use `Whiteout` to move an entry and create a whiteout at its original name in the same operation. If both names already refer to the same inode, `Whiteout` succeeds as a no-op. Use `WhiteoutNoReplace` to protect an existing destination. An EEXIST conflict leaves both names intact. On a backing filesystem such as XFS, the whiteout is a character-device inode with device number 0:0. The modes require backing filesystem support and are subject to Linux's permissions and security policy for whiteout creation. [Linux 7.0 rename implementation](https://github.com/torvalds/linux/blob/v7.0/fs/namei.c) · [XFS whiteout implementation](https://github.com/torvalds/linux/blob/v7.0/fs/xfs/xfs_inode.c)

With `RenameAt`, each relative name uses its matching borrowed directory. Both directories must be live even when absolute names ignore them. Both rename operations use ordinary Linux path resolution and allow traversal outside the starting directory. The library does not emulate modes with existence checks or multiple renames. Filesystem support failures and cross-mount errors retain errno. Entry replacement/exchange is atomic, but later lookups are separate operations; success does not promise crash durability or synchronize storage.

## Copy-on-write working copies

Open `source` for reading and create an empty `workingCopy` for writing without append mode. Use regular files on the same reflink-capable filesystem.

```go
if err := file.Clone(source, workingCopy); err != nil {
    return err
}
```

`Clone` shares file data from byte zero. Subsequent writes to shared blocks affect only the file being written. Both handles remain open and retain their offsets. A successful clone leaves existing destination data past the cloned range in place. Linux can reject cloning into a larger destination with EINVAL when the source ends in a partial filesystem block. [Linux FICLONE manual](https://man7.org/linux/man-pages/man2/FICLONERANGE.2const.html) · [Linux remap implementation](https://github.com/torvalds/linux/blob/v7.0/fs/remap_range.c)

The caller handles metadata copying, cleanup, publication, and synchronization. Filesystem rejection and cross-device errors retain their errno so callers can decide whether to fall back to a byte copy.

## Sparse-file extents

Use `file.ReadExtents` to inspect mapped ranges in an open file through FIEMAP. Supply a byte offset, a positive byte length, and a page limit from 1 to 1024. For each returned extent, Linux supplies a logical offset, a length, and flags. Gaps between extents represent holes in the reported layout. The first and last extents can cross the requested boundaries, so intersect them with the range when processing bytes. [Linux FIEMAP documentation](https://docs.kernel.org/filesystems/fiemap.html#extent-mapping)

Use the current file size as the exclusive end to scan the visible bytes of an open sparse image.

```go
info, err := image.Stat()
if err != nil {
    return err
}
end := uint64(info.Size())
for offset := uint64(0); offset < end; {
    page, err := file.ReadExtents(image, offset, end-offset, 128)
    if err != nil {
        return err
    }
    for _, extent := range page.Extents {
        start := max(offset, extent.Offset)
        stop := min(end, extent.Offset+extent.Length)
        fmt.Printf("[%d, %d) flags=%#x\n", start, stop, extent.Flags)
    }
    if page.NextOffset == 0 {
        break
    }
    offset = page.NextOffset
}
```

Keep the original exclusive end when following `NextOffset`. A zero continuation offset means the requested range is finished, including when the page is empty. Use the flags to distinguish states such as `file.ExtentShared` and `file.ExtentUnwritten`. Buffered writes can be readable while a mapping still reports `ExtentUnwritten`. Unknown bits are preserved, and extents with delayed or unknown allocation remain part of the reported layout. [Linux FIEMAP flags](https://docs.kernel.org/filesystems/fiemap.html#extent-mapping)

The call borrows the file and preserves its current position. Coordinate writers, truncation, and allocation changes across pages when the scan needs a stable layout. Call `File.Sync` first if the workflow needs to flush buffered writes before mapping. Each query can block and filesystem errors retain their errno. [File verification](verification.md#file-verification)

## Allocation and ranges

Reserve storage for a log segment before writing the first record. Size preservation keeps the logical end of the file at the last written record.

```go
if err := file.Fallocate(segment, file.Allocate|file.KeepSize, 0, 64*1024); err != nil {
    return err
}
```

Pass a writable open file, a mode, and a byte offset and length. The [executable example](../file/example_test.go) writes a record to a preallocated segment.

| Mode | File effect |
| --- | --- |
| `Allocate` (zero) | Reserves storage and extends the file when the range ends beyond EOF. Existing data is preserved. Add `KeepSize` to preserve EOF. |
| `PunchHole` with `KeepSize` | Frees whole blocks and zeros partial blocks in the range. Size stays the same. |
| `ZeroRange` | Zeros the range and reserves storage for it. Add `KeepSize` to preserve EOF. |
| `CollapseRange` | Removes bytes, shifts later data toward the start, and shrinks the file. The range must end before EOF. |
| `InsertRange` | Inserts a hole, shifts later data toward the end, and grows the file. The insertion offset must be before EOF. |
| `UnshareRange` | Reserves storage and makes shared blocks in the range private while preserving existing data. Add `KeepSize` to preserve EOF. |
| `WriteZeroes` | Zeros the range and prepares its mappings for subsequent overwrites. Extends the file if the range ends beyond EOF. Use it alone. |

Offsets must be nonnegative and lengths positive. Invalid inputs match `os.ErrInvalid`. A range end outside the signed 64-bit range returns EFBIG. The filesystem checks alignment and can reject a mode with EOPNOTSUPP. Collapse and insert commonly require both offset and length to be aligned to the filesystem's block size. KeepSize is required for hole punching and cannot be combined with collapse or insert.

Use `UnshareRange|KeepSize` before overwriting a range in a [reflinked working copy](#copy-on-write-working-copies) when the logical file size must stay fixed. The filesystem determines the allocation granularity. An unaligned range can affect extent sharing at its boundary blocks while preserving their contents. The [allocation example](../file/example_test.go) treats the reservation as optional. See [mount verification](verification.md#mount-verification) for the test on real reflinked files.

Use `WriteZeroes` to prepare a new or reusable database segment for in-place overwrites. On Linux 7.0, ext4 requires backing storage that advertises write zeroes with unmap and returns EOPNOTSUPP when that capability is absent. Ext4 also supports partial edge blocks and preserves bytes outside the requested range. The [database segment example](../file/example_test.go) treats preparation as optional. [Linux 7.0 ext4 implementation](https://github.com/torvalds/linux/blob/v7.0/fs/ext4/extents.c)

Fallocate borrows the open file and preserves its current offset. Coordinate overlapping reads, writes, mappings, and range mutations at the application level. The call can block in the kernel. Errors use `*os.PathError` and preserve errno. The package passes the operation to Linux without fallback or rollback. Use the usual file synchronization calls for durability. [Linux fallocate(2)](https://man7.org/linux/man-pages/man2/fallocate.2.html)

## Access advice and readahead

Set sequential advice before scanning a segment. Use readahead to request advance reads for the first part of the scan.

```go
if err := file.Fadvise(segment, file.Sequential, 0, 0); err != nil {
    return err
}
if err := file.Readahead(segment, 0, 64*1024); err != nil {
    return err
}
```

`Fadvise` accepts one hint. `Normal` restores defaults, `Random` disables automatic file readahead, `Sequential` increases the readahead window, and `NoReuse` tells Linux that accesses need not protect pages from reclamation. These four hints affect the open file description and are shared by duplicated handles. `WillNeed` requests advance reads for the byte range, and `DontNeed` asks Linux to reclaim cached pages in the range. The kernel and filesystem may limit or ignore every hint. [Linux 7.0 advice implementation](https://github.com/torvalds/linux/blob/v7.0/mm/fadvise.c)

`Readahead` requires a readable handle. Linux can round requests to pages, limit the work, and block while resolving filesystem metadata. On Linux 7.0, a request for an ordinary tmpfs file can succeed without starting advance reads. Cache residency can change at any time. [Linux 7.0 readahead implementation](https://github.com/torvalds/linux/blob/v7.0/mm/readahead.c) · [Linux 7.0 tmpfs implementation](https://github.com/torvalds/linux/blob/v7.0/mm/shmem.c)

Both calls borrow the file and preserve its current offset. Offsets and lengths are nonnegative byte counts. A zero length requests the range through EOF. A negative offset or length matches `os.ErrInvalid`, and a range end above `MaxInt64` returns EFBIG.

## Data and filesystem synchronization

After writing a record to an existing write-ahead log, use `file.Fdatasync(log)` to synchronize its data and the metadata needed to retrieve it, including size changes. For broader file metadata, use the standard `log.Sync()`. If a new or renamed directory entry must be durable, synchronize its containing directory separately with `dir.Sync()`.

Use `file.SyncFS(dir)` for an explicit filesystem-wide checkpoint. A regular file or directory handle identifies the containing filesystem. The operation can synchronize other files and report writeback errors unrelated to the supplied file. Both synchronization calls preserve the input's offset and can block. Coordinate transaction ordering and recovery in the application. [Linux 7.0 synchronization implementation](https://github.com/torvalds/linux/blob/v7.0/fs/sync.c)

For a mapped database segment, grow and allocate the file with `Fallocate` before opening a writable shared mapping. `KeepSize` alone leaves the logical end of the file where it was. After writing, use `Region.Sync` for the mapped range and `Fdatasync` for file data and metadata needed to retrieve it, including the new length. The example closes the mapping and reopens the file to check the stored header. [Mapped segment example](../file/example_test.go), [mmap synchronization](mmap.md#synchronize-a-region).

### Request buffered range writeback

After appending a chunk to a buffered segment, call `file.SyncRange(segment, file.Writeback, offset, length)` and check the error before continuing to write. At commit, use `file.Fdatasync(segment)` to synchronize the file data and metadata needed to retrieve it. Use `segment.Sync()` when other file metadata also matters, and synchronize the directory separately when the segment's name needs to survive a crash. Range writeback only manages page-cache data. [Executable buffered segment example](../file/example_test.go)

The offset and length are in bytes. Zero length reaches through EOF. Linux operates on whole pages, so a range that starts or ends inside a page can include bytes outside the range. `WaitBefore` waits for outstanding writeback before `Writeback` submits dirty pages. `WaitAfter` waits for outstanding writeback after the request. Either wait flag can also be used on its own. Zero flags let Linux validate the request without doing writeback. Even `Writeback` alone can block. The call preserves the file offset and returns native errors so the caller can choose filesystem policy and fallback. [Linux sync_file_range(2)](https://man7.org/linux/man-pages/man2/sync_file_range.2.html)

## Whole-file advisory locking

Have each cooperating writer open the shared log segment with `os.O_APPEND` so writes start at the end of the file. Call `file.Flock(segment, file.LockExclusive|file.LockNonblock)` before appending. Handle `EWOULDBLOCK` through `errors.Is` if another worker holds an incompatible lock. Readers can acquire `LockShared` while other readers hold shared locks. Call `file.Flock(segment, file.Unlock)` to release the lock and keep using the file. Pass exactly one operation, with `LockNonblock` optional. See the [executable example](../file/example_test.go).

Each open file description has one lock. Duplicated or inherited descriptors that refer to the same description share it. Unlocking through any of them releases it, as does closing the final reference. Separate opens compete even within one process. Switching between shared and exclusive mode can release the old lock before acquiring the new one. A failed conversion can leave the file unlocked. [Linux 7.0 locking implementation](https://github.com/torvalds/linux/blob/v7.0/fs/locks.c)

Blocking acquisition can occupy an OS thread. Closing the file or setting a Go deadline does not interrupt a pending call. `LockNonblock` prevents waiting for a conflicting lock. Local locks are advisory and require all participants to cooperate. NFS and SMB can emulate `flock` with whole-file byte-range locks, depending on the server and mount options. NFS can require write access for an exclusive lock, and SMB can enforce the lock on I/O through separate opens. [Linux flock(2)](https://man7.org/linux/man-pages/man2/flock.2.html)

## Byte-range advisory locking

To update one record in a file shared by cooperating workers, open the file for writing and call `file.SetRecordLock(store, file.OFDLocks, lock)` with a `file.RecordLock` whose `Type` is `file.LockWrite` and whose `Range` covers the record. Use `WriteAt` to update that record, then set `lock.Type = file.LockRelease` and pass it to `SetRecordLock` to release those bytes. Readers with readable handles can share a range using `file.LockRead`. [Executable example](../file/example_test.go)

Choose `file.OFDLocks` when workers need separate open file descriptions. Each separate open can contend with other opens, even in one process. Duplicates and inherited references share the locks, and the final close releases them. Choose `file.POSIXLocks` when cooperating with a process-associated protocol. Closing any descriptor for the inode in that process releases all of its POSIX locks on the inode. A POSIX lock survives exec unless a close releases it, and fork does not transfer the parent's POSIX locks to the child. The two scopes can conflict with each other. Local `Flock` locks operate independently of record locks. [Linux fcntl_locking(2)](https://man7.org/linux/man-pages/man2/fcntl_locking.2.html)

`LockRange.Whence` accepts Go's `io.SeekStart`, `io.SeekCurrent`, and `io.SeekEnd`. `Start` is signed and Linux resolves it at the time of each call without moving the file offset. A positive `Length` covers bytes starting at the resolved position. A negative length covers bytes preceding that position, excluding the position itself. A zero length extends through future file growth. Use absolute offsets if the file position or size can change between acquisition and release. Linux rejects resolved ranges before byte zero and preserves native overflow errors. [Linux 7.0 range resolution](https://github.com/torvalds/linux/blob/v7.0/fs/locks.c)

`SetRecordLock` returns `EAGAIN` or `EACCES` on contention. Use `WaitRecordLock` for kernel blocking acquisition. It can occupy an OS thread, and file close and Go deadlines do not interrupt that wait. The call preserves `EINTR` when the kernel returns it, and POSIX waits can return `EDEADLK` when Linux detects a cycle. Linux does not perform this deadlock check for OFD locks. [Linux fcntl_locking(2)](https://man7.org/linux/man-pages/man2/fcntl_locking.2.html)

`QueryRecordLock` reports one incompatible lock, if present, with an absolute range and the kernel's owner PID. It ignores locks belonging to the selected owner and reserves no bytes. A local POSIX owner has a PID in the caller's namespace, or zero if invisible there. An OFD conflict reports `-1`. Network filesystems can impose additional locking rules or lose server-side locks. [Linux 7.0 owner reporting](https://github.com/torvalds/linux/blob/v7.0/fs/locks.c)

## Coverage boundary

Ordinary creation, I/O, logical resizing, and `File.Sync` use standard Go operations. The supported opening flags are declared in [OpenFlags](../file/open.go).

The allocation API accepts the modes in the table. [Linux 7.0 allocation definitions](https://github.com/torvalds/linux/blob/v7.0/include/uapi/linux/falloc.h)

Statx accepts the named field masks above, including individual basic bits. `Clone` supports whole-file reflinks. Range cloning and device control are outside the current surface. [Linux 7.0 statx definitions](https://github.com/torvalds/linux/blob/v7.0/include/uapi/linux/stat.h)

## Ownership, errors, and verification

Use `file.IsNilOrZero(f)` to check whether `f` is nil or points to a zero-value `os.File`. Both open and closed files return false, so handle `os.ErrClosed` when performing the operation.

Every input is borrowed for one call and stays caller-owned on success and failure. Descriptor references are pinned internally against concurrent Close; operations either use the original open description or fail with `os.ErrClosed`. File status flags and offsets are preserved. Separate calls are safe concurrently, while logical sequences require caller coordination. No context or syscall-deadline API is promised.

Options rejected by Go validation match `os.ErrInvalid` before file access. Nil files match `os.ErrInvalid`, and closed files match `os.ErrClosed`. Kernel failures such as EEXIST, ELOOP, EXDEV, EAGAIN, EACCES, and ENOTDIR retain identity through `errors.Is`. `Link`, `LinkAt`, `Rename`, `RenameAt`, and `Clone` use `*os.LinkError`. Other operations use `*os.PathError`. A failed `Open` or `OpenAt` returns nil with nothing for the caller to clean up.

Run `make specs package=file` for the real-kernel race and coverage suite. The [file verification guide](verification.md#file-verification) describes temporary filesystem prerequisites and the isolated metadata scenario. The [mount verification guide](verification.md#mount-verification) covers the fs-verity scenarios. The [design note](agents/accepted-design/file.md) explains API tradeoffs.
