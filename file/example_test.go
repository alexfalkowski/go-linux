//go:build linux

package file_test

import (
	"errors"
	"fmt"
	"io"
	"math/bits"
	"os"
	"path/filepath"
	"strings"

	"github.com/alexfalkowski/go-linux/v7/file"
	"github.com/alexfalkowski/go-linux/v7/mmap"
	"github.com/alexfalkowski/go-linux/v7/procfs"
)

func ExampleOpenAt() {
	path, err := os.MkdirTemp("", "file-example-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(path)

	dir, err := os.Open(path)
	if err != nil {
		panic(err)
	}
	defer dir.Close()

	if err := os.WriteFile(filepath.Join(path, "config"), []byte("hello"), 0o600); err != nil {
		panic(err)
	}

	opened, err := file.OpenAt(dir, "config", file.OpenOptions{
		Resolve: file.Beneath | file.NoSymlinks | file.NoXDev,
	})
	if err != nil {
		panic(err)
	}
	defer opened.Close()

	contents, err := io.ReadAll(opened)
	if err != nil {
		panic(err)
	}

	metadata, err := file.Stat(opened, file.MaskSize|file.MaskBirthTime)
	if err != nil {
		panic(err)
	}

	if metadata.Mask&file.MaskSize == 0 {
		panic("size unavailable")
	}

	fmt.Println(string(contents), metadata.Size)

	// Output: hello 5
}

func ExampleLink() {
	path, err := os.MkdirTemp("", "manifest-example-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(path)

	draft, err := file.Open(path, file.TempFile|file.WriteOnly, 0o600)
	if err != nil {
		panic(err)
	}
	defer draft.Close()

	if _, err := draft.WriteString("ready"); err != nil {
		panic(err)
	}
	name := filepath.Join(path, "manifest")
	if err := file.Link(draft, name); err != nil {
		panic(err)
	}

	manifest, err := os.ReadFile(name)
	if err != nil {
		panic(err)
	}
	fmt.Println(string(manifest))

	// Output: ready
}

func ExampleLinkAt() {
	path, err := os.MkdirTemp("", "publish-example-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(path)

	dir, err := os.Open(path)
	if err != nil {
		panic(err)
	}
	defer dir.Close()

	draft, err := file.OpenAt(dir, ".", file.OpenOptions{
		Flags:   file.TempFile | file.WriteOnly,
		Perm:    0o600,
		Resolve: file.Beneath,
	})
	if err != nil {
		panic(err)
	}
	defer draft.Close()

	if _, err := draft.WriteString("ready"); err != nil {
		panic(err)
	}
	if err := file.LinkAt(draft, dir, "manifest"); err != nil {
		panic(err)
	}

	manifest, err := os.ReadFile(filepath.Join(path, "manifest"))
	if err != nil {
		panic(err)
	}
	fmt.Println(string(manifest))

	// Output: ready
}

func ExampleOpen() {
	path, err := os.MkdirTemp("", "journal-example-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(path)

	name := filepath.Join(path, "journal")
	journal, err := file.Open(name, file.WriteOnly|file.Create|file.Append|file.DataSync, 0o600)
	if err != nil {
		panic(err)
	}
	defer journal.Close()

	n, err := journal.WriteString("commit\n")
	if err != nil {
		panic(err)
	}
	fmt.Printf("wrote %d bytes\n", n)

	// Output: wrote 7 bytes
}

func ExampleStat() {
	status, err := os.Open("/proc/self/status")
	if err != nil {
		panic(err)
	}
	defer status.Close()

	mask := file.MaskDirectIOAlignment | file.MaskDirectIOReadAlignment
	metadata, err := file.Stat(status, mask)
	if err != nil {
		panic(err)
	}
	if metadata.Mask&file.MaskDirectIOAlignment == 0 {
		fmt.Println("Direct I/O alignment unavailable")
		return
	}
	if metadata.DirectIOMemoryAlignment == 0 {
		fmt.Println("Direct I/O unsupported")
		return
	}

	readAlignment := metadata.DirectIOOffsetAlignment
	if metadata.Mask&file.MaskDirectIOReadAlignment != 0 && metadata.DirectIOReadOffsetAlignment != 0 {
		readAlignment = metadata.DirectIOReadOffsetAlignment
	}
	fmt.Printf("Read offset alignment: %d bytes\n", readAlignment)

	// Output: Direct I/O alignment unavailable
}

// The counts depend on the filesystem containing the open directory. This
// sample uses an empty 1 MiB tmpfs with room for 16 inodes.
//
//	1048576 bytes available, 15 inodes free
func ExampleStatFS() {
	dir, err := os.Open(".")
	if err != nil {
		panic(err)
	}
	defer dir.Close()

	stats, err := file.StatFS(dir)
	if err != nil {
		panic(err)
	}
	if stats.FragmentSize <= 0 {
		fmt.Println("Filesystem fragment size unavailable")
		return
	}

	high, available := bits.Mul64(stats.AvailableBlocks, uint64(stats.FragmentSize))
	if high != 0 {
		fmt.Println("Available bytes exceed uint64")
		return
	}
	fmt.Printf("%d bytes available, %d inodes free\n", available, stats.FreeInodes)
}

// This example runs with the current directory set to a mount point. On a
// 1 MiB tmpfs with 16 inodes and one file using a 4 KiB page, it prints:
//
//	1048576 bytes total, 1044480 bytes available, 14 inodes free
func ExampleStatFS_selectedMount() {
	path, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	mounts, err := selfMounts()
	if err != nil {
		panic(err)
	}

	for _, selected := range mounts {
		if selected.MountPoint != path {
			continue
		}
		capacity, err := readMountCapacity(selected)
		if errors.Is(err, errMountIdentity) {
			continue
		}
		if err != nil {
			panic(err)
		}
		fmt.Printf("%d bytes total, %d bytes available, %d inodes free\n", capacity.total, capacity.available, capacity.freeInodes)
		return
	}
	fmt.Println("No capacity sample for the working directory")
}

// This example uses a temporary filesystem that supports FIEMAP.
//
//	First extent starts at byte 1048576
func ExampleReadExtents() {
	f, err := os.CreateTemp("", "sparse-image-")
	if err != nil {
		panic(err)
	}
	defer os.Remove(f.Name())
	defer f.Close()

	const dataOffset = 1 << 20
	record := []byte("image data")
	if _, err := f.WriteAt(record, dataOffset); err != nil {
		panic(err)
	}
	if err := f.Sync(); err != nil {
		panic(err)
	}

	page, err := file.ReadExtents(f, 0, dataOffset+uint64(len(record)), 1)
	if err != nil {
		panic(err)
	}
	if len(page.Extents) != 0 {
		fmt.Printf("First extent starts at byte %d\n", page.Extents[0].Offset)
	}
}

func ExampleRename() {
	path, err := os.MkdirTemp("", "publish-example-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(path)

	pending := filepath.Join(path, "pending")
	active := filepath.Join(path, "active")
	if err := os.WriteFile(pending, []byte("new"), 0o600); err != nil {
		panic(err)
	}
	if err := file.Rename(pending, active, file.NoReplace); err != nil {
		panic(err)
	}

	contents, err := os.ReadFile(active)
	if err != nil {
		panic(err)
	}
	fmt.Println(string(contents))

	// Output: new
}

func ExampleRenameAt() {
	path, err := os.MkdirTemp("", "rename-example-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(path)

	dir, err := os.Open(path)
	if err != nil {
		panic(err)
	}
	defer dir.Close()

	if err := os.WriteFile(filepath.Join(path, "ready"), []byte("new"), 0o600); err != nil {
		panic(err)
	}

	if err := os.WriteFile(filepath.Join(path, "active"), []byte("old"), 0o600); err != nil {
		panic(err)
	}

	if err := file.RenameAt(dir, "ready", dir, "active", file.Exchange); err != nil {
		panic(err)
	}

	active, err := os.ReadFile(filepath.Join(path, "active"))
	if err != nil {
		panic(err)
	}

	previous, err := os.ReadFile(filepath.Join(path, "ready"))
	if err != nil {
		panic(err)
	}

	fmt.Println(string(active), string(previous))

	// Output: new old
}

func ExampleFallocate() {
	path, err := os.MkdirTemp("", "allocation-example-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(path)

	segment, err := os.Create(filepath.Join(path, "segment"))
	if err != nil {
		panic(err)
	}
	defer segment.Close()

	// Reserve space for the next log segment before appending any records.
	if err := file.Fallocate(segment, file.Allocate|file.KeepSize, 0, 64*1024); err != nil {
		panic(err)
	}
	if _, err := segment.WriteString("record\n"); err != nil {
		panic(err)
	}

	info, err := segment.Stat()
	if err != nil {
		panic(err)
	}
	fmt.Println(info.Size())

	// Output: 7
}

func ExampleFallocate_mappedSegment() {
	segment, err := os.CreateTemp("", "mapped-segment-*.db")
	if err != nil {
		panic(err)
	}
	defer os.Remove(segment.Name())
	defer segment.Close()

	if err := file.Fallocate(segment, file.Allocate, 0, int64(os.Getpagesize())); err != nil {
		panic(err)
	}
	info, err := segment.Stat()
	if err != nil {
		panic(err)
	}
	region, err := mmap.Map(segment, 0, int(info.Size()), mmap.Options{
		Mode:       mmap.Shared,
		Protection: mmap.Read | mmap.Write,
	})
	if err != nil {
		panic(err)
	}
	defer region.Close()

	const header = "index-v1"
	copy(region.Bytes(), header)
	if err := region.Sync(mmap.SyncOptions{}); err != nil {
		panic(err)
	}
	if err := file.Fdatasync(segment); err != nil {
		panic(err)
	}
	if err := region.Close(); err != nil {
		panic(err)
	}

	reader, err := os.Open(segment.Name())
	if err != nil {
		panic(err)
	}
	defer reader.Close()

	var reopened [len(header)]byte
	if _, err := io.ReadFull(reader, reopened[:]); err != nil {
		panic(err)
	}
	fmt.Println(string(reopened[:]))

	// Output: index-v1
}

func ExampleReadahead() {
	path, err := os.MkdirTemp("", "scan-example-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(path)

	name := filepath.Join(path, "segment")
	if err := os.WriteFile(name, []byte("record\n"), 0o600); err != nil {
		panic(err)
	}
	segment, err := os.Open(name)
	if err != nil {
		panic(err)
	}
	defer segment.Close()

	if err := file.Fadvise(segment, file.Sequential, 0, 0); err != nil {
		panic(err)
	}
	if err := file.Readahead(segment, 0, 64*1024); err != nil {
		panic(err)
	}
	record, err := io.ReadAll(segment)
	if err != nil {
		panic(err)
	}
	fmt.Print(string(record))

	// Output: record
}

func ExampleFdatasync() {
	log, err := os.CreateTemp("", "wal-example-")
	if err != nil {
		panic(err)
	}
	defer os.Remove(log.Name())
	defer log.Close()

	if _, err := log.WriteString("record\n"); err != nil {
		panic(err)
	}
	if err := file.Fdatasync(log); err != nil {
		panic(err)
	}
	fmt.Println("log data synchronized")

	// Output: log data synchronized
}

func ExampleFdatasync_rotateLog() {
	directory, err := os.MkdirTemp("", "rotate-log-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(directory)

	if err := writeRotatedLog(directory); err != nil {
		panic(err)
	}
	records, err := replayRotatedLog(directory)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%q\n", records)

	// Output: ["first" "second" "third" "fourth"]
}

func ExampleSyncRange() {
	segment, err := os.CreateTemp("", "buffered-segment-*")
	if err != nil {
		panic(err)
	}
	defer os.Remove(segment.Name())
	defer segment.Close()

	const first = "first record\n"
	if _, err := segment.WriteString(first); err != nil {
		panic(err)
	}
	if err := file.SyncRange(segment, file.Writeback, 0, int64(len(first))); err != nil {
		panic(err)
	}
	if _, err := segment.WriteString("second record\n"); err != nil {
		panic(err)
	}
	if err := file.Fdatasync(segment); err != nil {
		panic(err)
	}
	if err := segment.Close(); err != nil {
		panic(err)
	}

	contents, err := os.ReadFile(segment.Name())
	if err != nil {
		panic(err)
	}
	fmt.Print(string(contents))

	// Output:
	// first record
	// second record
}

func ExampleFlock() {
	path, err := os.MkdirTemp("", "locked-segment-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(path)

	name := filepath.Join(path, "segment")
	if err := os.WriteFile(name, []byte("first record\n"), 0o600); err != nil {
		panic(err)
	}

	// Each worker opens the same file in append mode before taking a lock.
	segment, err := os.OpenFile(name, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		panic(err)
	}
	defer segment.Close()

	if err := file.Flock(segment, file.LockExclusive|file.LockNonblock); err != nil {
		panic(err)
	}
	if _, err := segment.WriteString("second record\n"); err != nil {
		panic(err)
	}
	if err := file.Flock(segment, file.Unlock); err != nil {
		panic(err)
	}

	contents, err := os.ReadFile(name)
	if err != nil {
		panic(err)
	}
	fmt.Print(string(contents))

	// Output:
	// first record
	// second record
}

func ExampleSetRecordLock() {
	store, err := os.CreateTemp("", "record-store-*")
	if err != nil {
		panic(err)
	}
	defer os.Remove(store.Name())
	defer store.Close()
	if _, err := store.WriteString("one\ntwo\n"); err != nil {
		panic(err)
	}

	// Each worker opens the store independently and locks the record it updates.
	lock := file.RecordLock{Type: file.LockWrite, Range: file.LockRange{Start: 4, Length: 4}}
	if err := file.SetRecordLock(store, file.OFDLocks, lock); err != nil {
		panic(err)
	}
	if _, err := store.WriteAt([]byte("new\n"), lock.Range.Start); err != nil {
		panic(err)
	}
	lock.Type = file.LockRelease
	if err := file.SetRecordLock(store, file.OFDLocks, lock); err != nil {
		panic(err)
	}

	contents, err := os.ReadFile(store.Name())
	if err != nil {
		panic(err)
	}
	fmt.Print(string(contents))

	// Output:
	// one
	// new
}

func ExampleFallocate_unshareRange() {
	segment, err := os.CreateTemp("", "working-copy-*.db")
	if err != nil {
		panic(err)
	}
	defer os.Remove(segment.Name())
	defer segment.Close()
	if _, err := segment.WriteString("record\n"); err != nil {
		panic(err)
	}

	// For a reflinked working copy, make this segment private before writing.
	// This caller treats the reservation as optional on unsupported filesystems.
	const segmentSize = 64 * 1024
	if err := file.Fallocate(segment, file.UnshareRange|file.KeepSize, 0, segmentSize); err != nil && !errors.Is(err, errors.ErrUnsupported) {
		panic(err)
	}

	contents, err := os.ReadFile(segment.Name())
	if err != nil {
		panic(err)
	}
	fmt.Print(string(contents))

	// Output: record
}

func ExampleFallocate_writeZeroes() {
	segment, err := os.CreateTemp("", "database-segment-*")
	if err != nil {
		panic(err)
	}
	defer os.Remove(segment.Name())
	defer segment.Close()

	// Prepare a new segment for overwrites when the storage supports it.
	const segmentSize = 64 * 1024
	if err := file.Fallocate(segment, file.WriteZeroes, 0, segmentSize); err != nil && !errors.Is(err, errors.ErrUnsupported) {
		panic(err)
	}
	record := []byte("record")
	recordOffset := int64(segmentSize - len(record))
	if _, err := segment.WriteAt(record, recordOffset); err != nil {
		panic(err)
	}

	info, err := segment.Stat()
	if err != nil {
		panic(err)
	}
	fmt.Println(info.Size())

	// Output: 65536
}

func writeRotatedLog(directory string) (err error) {
	dir, err := os.Open(directory)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, dir.Close())
	}()

	// Keep one lock across rotation. Closing this handle releases the lock.
	lock, err := os.OpenFile(filepath.Join(directory, "writer.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, lock.Close())
	}()
	if err := file.Flock(lock, file.LockExclusive|file.LockNonblock); err != nil {
		return err
	}

	if err := writeLogSegment(filepath.Join(directory, "0001.pending"), "first\nsecond\n"); err != nil {
		return err
	}
	if err := file.RenameAt(dir, "0001.pending", dir, "0001.log", file.NoReplace); err != nil {
		return err
	}
	// The file sync covers the records. The directory sync covers the name.
	if err := dir.Sync(); err != nil {
		return err
	}

	// The active segment ends with bytes that do not complete a record.
	if err := writeLogSegment(filepath.Join(directory, "0002.log"), "third\nfourth\npartial"); err != nil {
		return err
	}
	return dir.Sync()
}

func writeLogSegment(path, records string) (err error) {
	segment, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, segment.Close())
	}()

	if err := file.Fallocate(segment, file.Allocate|file.KeepSize, 0, 64*1024); err != nil {
		return err
	}
	if _, err := segment.WriteString(records); err != nil {
		return err
	}
	return file.Fdatasync(segment)
}

func replayRotatedLog(directory string) ([]string, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	var records []string
	for _, name := range []string{"0001.log", "0002.log"} {
		contents, err := root.ReadFile(name)
		if err != nil {
			return nil, err
		}
		for record := range strings.SplitAfterSeq(string(contents), "\n") {
			payload, complete := strings.CutSuffix(record, "\n")
			if !complete {
				break
			}
			records = append(records, payload)
		}
	}
	return records, nil
}

func selfMounts() ([]procfs.MountInfo, error) {
	fs, err := procfs.Open("/proc")
	if err != nil {
		return nil, err
	}
	self, err := fs.Self()
	if err != nil {
		return nil, err
	}
	return self.Mounts()
}

var errMountIdentity = errors.New("mount identity unavailable or changed")

type mountCapacity struct {
	total      uint64
	available  uint64
	freeInodes uint64
}

func readMountCapacity(selected procfs.MountInfo) (mountCapacity, error) {
	opened, err := os.Open(selected.MountPoint)
	if err != nil {
		return mountCapacity{}, err
	}
	defer opened.Close()

	metadata, err := file.Stat(opened, file.MaskMountID)
	if err != nil {
		return mountCapacity{}, err
	}
	identityAvailable := metadata.Mask&file.MaskMountID != 0
	if !identityAvailable || selected.ID <= 0 {
		return mountCapacity{}, errMountIdentity
	}
	if metadata.MountID != uint64(selected.ID) {
		return mountCapacity{}, errMountIdentity
	}

	stats, err := file.StatFS(opened)
	if err != nil {
		return mountCapacity{}, err
	}
	return capacityFromStats(stats)
}

func capacityFromStats(stats file.FilesystemStats) (mountCapacity, error) {
	if stats.FragmentSize <= 0 {
		return mountCapacity{}, errors.New("filesystem fragment size unavailable")
	}
	fragmentSize := uint64(stats.FragmentSize)
	totalHigh, total := bits.Mul64(stats.Blocks, fragmentSize)
	availableHigh, available := bits.Mul64(stats.AvailableBlocks, fragmentSize)
	if totalHigh != 0 || availableHigh != 0 {
		return mountCapacity{}, errors.New("filesystem capacity exceeds uint64")
	}
	return mountCapacity{total: total, available: available, freeInodes: stats.FreeInodes}, nil
}
