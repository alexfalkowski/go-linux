//go:build linux

package uring

import (
	"errors"
	"math"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Linux 7.4 io_uring_regbuf_desc and io_uring_rsrc_update2 flags.
const (
	resourceUpdateExtended = 1 << 1
	regbufUser             = 1
	regbufDMA              = 2
)

type bufferDescriptor struct {
	kind    uint32
	_       uint32
	size    uint64
	address uint64
	dma     int32
	target  int32
	_       [6]uint64
}

var _ [80]byte = [unsafe.Sizeof(bufferDescriptor{})]byte{}

// Buffer describes one extended registered-buffer update. The zero value
// clears a slot. Specify either Data alone or both DMABuf and Target.
type Buffer struct {
	// DMABuf is a borrowed DMA-BUF exported by a compatible driver.
	// Linux 7.4 block devices require a buffer smaller than 4 GiB.
	DMABuf *os.File
	// Target is the borrowed I/O target that imports DMABuf. Open block
	// devices with O_DIRECT. Keep a reference to this open file description
	// for later DMA submissions.
	Target *os.File
	// Data selects a nonempty slice with RegisterBuffers lifetime rules.
	Data []byte
}

// UpdateExtendedBuffers replaces consecutive registered slots using Linux
// 7.4 extended descriptors. Reserve slots with RegisterBuffers first.
// The returned count identifies the installed prefix, even on cleanup error.
// Uninstalled slots keep their old contents. Linux retains references for
// installed DMA slots. Fixed I/O in flight returns EBUSY. Kernels without
// IORING_FEAT_REGBUF_TYPES return EOPNOTSUPP without changing any slot.
func (q *Queue) UpdateExtendedBuffers(first int, buffers []Buffer) (int, error) {
	q.lockIO()
	defer q.unlockIO()
	if err := q.checkOpen(); err != nil {
		return 0, err
	}
	if err := q.checkFixedUpdate(first, len(buffers), len(q.buffers)); err != nil {
		return 0, err
	}
	for _, buffer := range buffers {
		if !buffer.valid() {
			return 0, os.ErrInvalid
		}
	}
	if q.ring.features&featRegbufTypes == 0 {
		return 0, unix.EOPNOTSUPP
	}

	fixed := make([]*fixedBuffer, len(buffers))
	descriptors := make([]bufferDescriptor, len(buffers))
	var fds []int32
	for i, buffer := range buffers {
		switch {
		case buffer.Data != nil:
			fixed[i] = pinFixedBuffer(buffer.Data)
			descriptors[i] = bufferDescriptor{kind: regbufUser, size: uint64(len(buffer.Data)), address: uint64(uintptr(unsafe.Pointer(&buffer.Data[0])))}
		case buffer.DMABuf != nil:
			desc, err := buffer.stageDMA()
			if err != nil {
				releaseFixedBuffers(fixed)
				return 0, errors.Join(err, closeStagedFiles(fds))
			}
			descriptors[i] = desc
			fds = append(fds, desc.dma, desc.target)
			// An installed slot without a Go slice is a DMA buffer.
			fixed[i] = &fixedBuffer{}
		}
	}
	update := buffersUpdate{
		offset: uint32(first), //nolint:gosec // checkFixedUpdate bounds first to a buffer slot.
		flags:  resourceUpdateExtended,
		data:   uint64(uintptr(unsafe.Pointer(&descriptors[0]))),
		count:  uint32(len(buffers)), //nolint:gosec // The fixed table bounds this count.
	}
	n, err := q.installBuffers(first, fixed, &update)
	runtime.KeepAlive(descriptors)
	return n, errors.Join(err, closeStagedFiles(fds))
}

func (buffer Buffer) valid() bool {
	if buffer.Data == nil {
		return (buffer.DMABuf == nil) == (buffer.Target == nil)
	}
	validLength := len(buffer.Data) > 0 && len(buffer.Data) <= math.MaxInt32
	return validLength && buffer.DMABuf == nil && buffer.Target == nil
}

func (buffer Buffer) stageDMA() (bufferDescriptor, error) {
	dma, err := duplicateFile(buffer.DMABuf)
	if err != nil {
		return bufferDescriptor{}, err
	}
	target, err := duplicateFile(buffer.Target)
	if err != nil {
		return bufferDescriptor{}, errors.Join(err, unix.Close(dma))
	}
	//nolint:gosec // Both descriptors are successful fcntl results.
	return bufferDescriptor{kind: regbufDMA, dma: int32(dma), target: int32(target)}, nil
}

// SubmitReadDMABufAt reads length bytes from target at offset into the start
// of a registered DMA-BUF. Linux requires the same open file description as
// the slot's Target and validates size and direct I/O alignment. The queue
// duplicates target through completion. Coordinate device access until Wait
// returns this completion or Close drains the queue.
func (q *Queue) SubmitReadDMABufAt(target *os.File, slot, length int, offset int64) (RequestID, error) {
	return q.submitDMA(target, slot, length, offset, opReadFixed)
}

// SubmitWriteDMABufAt writes from a registered DMA-BUF to target at offset.
// Submission, ownership and synchronization follow SubmitReadDMABufAt.
func (q *Queue) SubmitWriteDMABufAt(target *os.File, slot, length int, offset int64) (RequestID, error) {
	return q.submitDMA(target, slot, length, offset, opWriteFixed)
}

func (q *Queue) submitDMA(target *os.File, slot, length int, offset int64, opcode uint8) (RequestID, error) {
	q.lockIO()
	defer q.unlockIO()
	if err := q.checkOpen(); err != nil {
		return 0, err
	}
	if target == nil || offset < 0 || !q.validDMA(slot, length) {
		return 0, os.ErrInvalid
	}

	if err := q.checkCapacity(1); err != nil {
		return 0, err
	}
	fd, err := duplicateFile(target)
	if err != nil {
		return 0, err
	}
	entry := submissionEntry{
		opcode: opcode, flags: sqeAsync, offset: uint64(offset),
		length:   uint32(length), //nolint:gosec // Limited to MaxInt32 above.
		bufIndex: uint16(slot),   //nolint:gosec // Bounded by the fixed buffer table.
	}
	if opcode == opWriteFixed {
		entry.opFlags = unix.RWF_NOAPPEND
	}
	staged := fileSubmission(entry, &request{fd: fd, fixed: true})
	return q.submitStaged(staged)
}

func (q *Queue) validDMA(slot, length int) bool {
	if !slotInTable(slot, len(q.buffers)) || length <= 0 || length > math.MaxInt32 {
		return false
	}
	fixed := q.buffers[slot]
	return fixed != nil && fixed.data == nil
}
