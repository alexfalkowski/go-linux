//go:build linux

package uring

import (
	"errors"
	"math"
	"os"
	"runtime"
	"slices"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Linux 7.0 io_uring_register opcodes and resource-table limits.
const (
	registerBuffers   = 0
	unregisterBuffers = 1
	registerFiles     = 2
	unregisterFiles   = 3
	registerEventFD   = 4
	unregisterEventFD = 5
	updateFiles       = 6
	registerProbe     = 8
	updateBuffers     = 16
	probeSupported    = 1 << 0
	maxFixedFiles     = 1 << 20
	maxFixedBuffers   = 1 << 14
)

type probeOperation struct {
	opcode uint8
	_      uint8
	flags  uint16
	_      uint32
}

type operationProbe struct {
	_          uint8
	length     uint8
	_          [14]byte
	operations [opWritevFixed + 1]probeOperation
}

type filesUpdate struct {
	offset uint32
	_      uint32
	data   uint64
}

type buffersUpdate struct {
	offset uint32
	flags  uint32
	data   uint64
	_      uint64
	count  uint32
	_      uint32
}

var (
	_ [16]byte  = [unsafe.Sizeof(filesUpdate{})]byte{}
	_ [32]byte  = [unsafe.Sizeof(buffersUpdate{})]byte{}
	_ [512]byte = [unsafe.Sizeof(operationProbe{})]byte{}
)

type fixedBuffer struct {
	pin  runtime.Pinner
	data []byte
}

// RegisterFiles installs a fixed table of regular files indexed from zero.
// A nil entry reserves an empty slot. The table needs at least one slot.
// Linux owns a reference to each registered file, so callers may close their
// files after registration. A second table returns EBUSY.
//
// The queue temporarily duplicates the supplied files. Closing those
// duplicates releases the process's POSIX record locks on the affected
// inodes. If this cleanup fails after installation, the table remains installed.
func (q *Queue) RegisterFiles(files []*os.File) error {
	q.lockIO()
	defer q.unlockIO()

	if err := q.checkOpen(); err != nil {
		return err
	}
	if len(files) == 0 || len(files) > maxFixedFiles {
		return os.ErrInvalid
	}
	if q.files != 0 {
		return unix.EBUSY
	}

	if err := q.ring.probeFixedIO(); err != nil {
		return err
	}

	fds, err := stageFixedFiles(files)
	if err != nil {
		return err
	}

	_, err = q.ring.register(registerFiles, unsafe.Pointer(&fds[0]), uintptr(len(fds)))
	if err != nil {
		return errors.Join(err, closeStagedFiles(fds))
	}

	q.files = len(files)
	return closeStagedFiles(fds)
}

// UpdateFiles replaces consecutive slots starting at first. A nil entry
// clears the slot. It returns EBUSY while fixed I/O completions are unread.
// File ownership and the POSIX lock side effect match [Queue.RegisterFiles].
//
// The count is the number of leading replacements Linux reports. Linux can
// return a short count without an errno and may clear the first failing slot.
// When cleanup of temporary descriptors fails, the count still applies.
func (q *Queue) UpdateFiles(first int, files []*os.File) (int, error) {
	q.lockIO()
	defer q.unlockIO()

	if err := q.checkOpen(); err != nil {
		return 0, err
	}
	if err := q.checkFixedUpdate(first, len(files), q.files); err != nil {
		return 0, err
	}

	fds, err := stageFixedFiles(files)
	if err != nil {
		return 0, err
	}

	offset := uint32(first) //nolint:gosec // checkFixedUpdate bounds first to a file slot.
	update := filesUpdate{offset: offset, data: uint64(uintptr(unsafe.Pointer(&fds[0])))}
	n, err := q.ring.register(updateFiles, unsafe.Pointer(&update), uintptr(len(fds)))
	return n, errors.Join(err, closeStagedFiles(fds))
}

// UnregisterFiles removes the file table and releases its kernel references.
// It returns ENXIO without a table or EBUSY while fixed I/O completions are unread.
func (q *Queue) UnregisterFiles() error {
	q.lockIO()
	defer q.unlockIO()

	if err := q.checkOpen(); err != nil {
		return err
	}
	if err := q.checkFixedUpdate(0, q.files, q.files); err != nil {
		return err
	}
	if _, err := q.ring.register(unregisterFiles, nil, 0); err != nil {
		return err
	}

	q.files = 0
	return nil
}

// RegisterBuffers installs a fixed table of nonempty byte slices indexed from
// zero. A nil slice reserves an empty slot. The table needs at least one slot.
// External mappings must remain open and backed by the same pages throughout
// registration, including between requests. Before discarding pages, resizing,
// or remapping, clear every affected slot, unregister the table, or close the
// queue. Register the current view before reusing it for fixed I/O. Linux
// charges applicable locked memory limits. A second table returns EBUSY.
func (q *Queue) RegisterBuffers(buffers [][]byte) error {
	q.lockIO()
	defer q.unlockIO()

	if err := q.checkOpen(); err != nil {
		return err
	}
	if len(buffers) == 0 || len(buffers) > maxFixedBuffers {
		return os.ErrInvalid
	}
	if q.buffers != nil {
		return unix.EBUSY
	}

	if err := q.ring.probeFixedIO(); err != nil {
		return err
	}

	fixed, vectors, err := pinFixedBuffers(buffers)
	if err != nil {
		return err
	}

	if _, err := q.ring.register(registerBuffers, unsafe.Pointer(&vectors[0]), uintptr(len(vectors))); err != nil {
		releaseFixedBuffers(fixed)
		return err
	}

	q.buffers = fixed
	return nil
}

// UpdateBuffers replaces consecutive slots starting at first. A nil slice
// clears its slot. It returns EBUSY while fixed I/O completions are unread.
// The count identifies the leading replacements Linux installed. A short
// count can have a nil error and leaves the remaining slots as they were.
// Installed buffers have the same backing-page lifetime as in [Queue.RegisterBuffers].
func (q *Queue) UpdateBuffers(first int, buffers [][]byte) (int, error) {
	q.lockIO()
	defer q.unlockIO()

	if err := q.checkOpen(); err != nil {
		return 0, err
	}
	if err := q.checkFixedUpdate(first, len(buffers), len(q.buffers)); err != nil {
		return 0, err
	}

	fixed, vectors, err := pinFixedBuffers(buffers)
	if err != nil {
		return 0, err
	}

	offset := uint32(first)       //nolint:gosec // checkFixedUpdate bounds first to a buffer slot.
	count := uint32(len(vectors)) //nolint:gosec // checkFixedUpdate bounds the slice length to the buffer table.
	update := buffersUpdate{
		offset: offset, data: uint64(uintptr(unsafe.Pointer(&vectors[0]))), count: count,
	}
	n, err := q.installBuffers(first, fixed, &update)
	runtime.KeepAlive(vectors)
	return n, err
}

func (q *Queue) installBuffers(first int, fixed []*fixedBuffer, update *buffersUpdate) (int, error) {
	n, err := q.ring.register(updateBuffers, unsafe.Pointer(update), unsafe.Sizeof(*update))
	if err != nil {
		releaseFixedBuffers(fixed)
		return 0, err
	}

	installed := q.buffers[first : first+n]
	releaseFixedBuffers(installed)
	copy(installed, fixed[:n])
	releaseFixedBuffers(fixed[n:])
	return n, nil
}

// UnregisterBuffers removes the buffer table and releases its pins. It
// returns ENXIO without a table or EBUSY while fixed I/O completions are unread.
func (q *Queue) UnregisterBuffers() error {
	q.lockIO()
	defer q.unlockIO()

	if err := q.checkOpen(); err != nil {
		return err
	}
	if err := q.checkFixedUpdate(0, len(q.buffers), len(q.buffers)); err != nil {
		return err
	}
	if _, err := q.ring.register(unregisterBuffers, nil, 0); err != nil {
		return err
	}

	releaseFixedBuffers(q.buffers)
	q.buffers = nil
	return nil
}

// SubmitReadFixedAt reads at offset into the first length bytes of bufferSlot
// from fileSlot. Both slots belong to this queue. Keep the buffer untouched
// until its terminal completion is returned or Close drains the queue. The
// direct I/O fork restriction in [Queue.SubmitReadAt] also applies.
func (q *Queue) SubmitReadFixedAt(fileSlot, bufferSlot, length int, offset int64) (RequestID, error) {
	return q.submitOperation(ReadFixedAt(fileSlot, bufferSlot, length, offset))
}

// SubmitWriteFixedAt writes the first length bytes of bufferSlot to fileSlot
// at offset, even when the file was opened with O_APPEND. Buffer lifetime and
// direct I/O rules match [Queue.SubmitReadFixedAt].
func (q *Queue) SubmitWriteFixedAt(fileSlot, bufferSlot, length int, offset int64) (RequestID, error) {
	return q.submitOperation(WriteFixedAt(fileSlot, bufferSlot, length, offset))
}

func (q *Queue) prepareFixed(fileSlot, bufferSlot, length int, offset int64, maxBytes int, operation uint8, flags uint32) (submission, error) {
	validSlots := slotInTable(fileSlot, q.files) && slotInTable(bufferSlot, len(q.buffers))
	if !validSlots || length <= 0 || length > maxBytes || offset < 0 {
		return submission{}, os.ErrInvalid
	}

	fixed := q.buffers[bufferSlot]
	if fixed == nil || length > len(fixed.data) {
		return submission{}, os.ErrInvalid
	}

	if err := q.checkCapacity(1); err != nil {
		return submission{}, err
	}

	entry := fixedEntry(fileSlot, bufferSlot, uint64(offset), operation, flags)
	entry.address = uint64(uintptr(unsafe.Pointer(&fixed.data[0])))
	entry.length = uint32(length) //nolint:gosec // Length is positive and bounded by the registered slice size.
	return submission{entry: entry}, nil
}

func fixedEntry(fileSlot, bufferSlot int, offset uint64, operation uint8, flags uint32) submissionEntry {
	kernelFile := int32(fileSlot)      //nolint:gosec // The file table has at most maxFixedFiles slots.
	kernelBuffer := uint16(bufferSlot) //nolint:gosec // The buffer table has at most maxFixedBuffers slots.
	return submissionEntry{
		opcode: operation, flags: sqeFixedFile | sqeAsync, fd: kernelFile, offset: offset,
		opFlags: flags, bufIndex: kernelBuffer,
	}
}

func (q *Queue) checkFixedUpdate(first, count, slots int) error {
	if slots == 0 {
		return unix.ENXIO
	}
	if q.fixedPending != 0 {
		return unix.EBUSY
	}
	if first < 0 || count <= 0 || first > slots-count {
		return os.ErrInvalid
	}
	return nil
}

func (r *ring) probeFixedIO() error {
	if r.fixedIOProbed {
		return nil
	}

	if err := r.probeOpcodes(opReadFixed, opWriteFixed); err != nil {
		return err
	}

	r.fixedIOProbed = true
	return nil
}

func (r *ring) probeFixedVectorIO() error {
	if r.fixedVectorProbed {
		return nil
	}

	if err := r.probeOpcodes(opReadvFixed, opWritevFixed); err != nil {
		return err
	}

	r.fixedVectorProbed = true
	return nil
}

func (r *ring) probeOpcodes(opcodes ...uint8) error {
	var probe operationProbe
	// Preserve the original probe count for policies that restrict io_uring_register.
	lastOpcode := max(opAsyncCancel, slices.Max(opcodes))
	count := len(probe.operations[:int(lastOpcode)+1])
	if _, err := r.register(registerProbe, unsafe.Pointer(&probe), uintptr(count)); err != nil {
		return err
	}

	for _, opcode := range opcodes {
		if opcode >= probe.length || probe.operations[opcode].flags&probeSupported == 0 {
			return os.NewSyscallError("io_uring_register probe", unix.EOPNOTSUPP)
		}
	}
	return nil
}

func (r *ring) register(operation uintptr, arg unsafe.Pointer, size uintptr) (int, error) {
	n, _, errno := unix.Syscall6(unix.SYS_IO_URING_REGISTER, uintptr(r.fd), operation, uintptr(arg), size, 0, 0)
	if errno != 0 {
		return 0, os.NewSyscallError("io_uring_register", errno)
	}

	return int(n), nil
}

func slotInTable(slot, slots int) bool {
	return slot >= 0 && slot < slots
}

func stageFixedFiles(files []*os.File) ([]int32, error) {
	fds := make([]int32, len(files))
	for index, file := range files {
		if file == nil {
			fds[index] = -1
			continue
		}

		fd, err := duplicateRegularFile(file)
		if err != nil {
			return nil, errors.Join(err, closeStagedFiles(fds[:index]))
		}

		fds[index] = int32(fd) //nolint:gosec // Linux descriptors are signed 32-bit integers.
	}
	return fds, nil
}

func closeStagedFiles(fds []int32) error {
	var closeErr error
	for _, fd := range fds {
		if fd >= 0 {
			closeErr = errors.Join(closeErr, os.NewSyscallError("close io_uring file reference", unix.Close(int(fd))))
		}
	}
	return closeErr
}

func pinFixedBuffers(buffers [][]byte) ([]*fixedBuffer, []unix.Iovec, error) {
	fixed := make([]*fixedBuffer, len(buffers))
	vectors := make([]unix.Iovec, len(buffers))
	for index, buffer := range buffers {
		if buffer == nil {
			continue
		}
		if len(buffer) == 0 || len(buffer) > math.MaxInt32 {
			releaseFixedBuffers(fixed[:index])
			return nil, nil, os.ErrInvalid
		}

		entry := pinFixedBuffer(buffer)
		fixed[index] = entry
		vectors[index].Base = &buffer[0]
		vectors[index].SetLen(len(buffer))
	}
	return fixed, vectors, nil
}

func releaseFixedBuffers(buffers []*fixedBuffer) {
	for _, buffer := range buffers {
		if buffer != nil {
			buffer.pin.Unpin()
			activePins.Delete(buffer)
		}
	}
}

func pinFixedBuffer(buffer []byte) *fixedBuffer {
	entry := &fixedBuffer{data: buffer}
	entry.pin.Pin(&buffer[0])
	activePins.Store(entry, struct{}{})
	return entry
}
