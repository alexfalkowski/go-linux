//go:build linux

package perf

import (
	"encoding/binary"
	"errors"
	"math"
	"os"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// MaxRingPages bounds the number of data pages allocated by [OpenSampler].
const MaxRingPages = 256

// SamplingConfig configures one event and its forward record ring.
type SamplingConfig struct {
	// Event selects the event and its accounting and scheduling flags.
	// Sampling accepts a standalone event with inheritance disabled.
	Event Config

	// Period requests the number of event units per sample, from 1 to 2^63-1.
	// Some software events emit each occurrence when SamplePeriod is requested.
	// Linux may throttle sampling.
	Period uint64

	// Fields selects the record layout. Zero produces header-only samples.
	Fields SampleFields

	// RingPages is the power-of-two number of data pages, up to MaxRingPages.
	// Zero selects eight data pages. Linux maps one additional metadata page.
	RingPages int
}

func (config SamplingConfig) attributes() (unix.PerfEventAttr, error) {
	attr, err := config.Event.attributes()
	if err != nil {
		return unix.PerfEventAttr{}, err
	}

	validPeriod := config.Period > 0 && config.Period <= math.MaxInt64
	validFields := config.Fields & ^supportedSampleFields == 0
	if !validPeriod || !validFields || config.Event.Flags&Inherit != 0 {
		return unix.PerfEventAttr{}, os.ErrInvalid
	}

	attr.Sample = config.Period
	attr.Sample_type = uint64(config.Fields)
	attr.Read_format = 0
	attr.Bits |= unix.PerfBitDisabled | unix.PerfBitWatermark | unix.PerfBitUseClockID
	if config.Event.Flags&ExcludeKernel != 0 {
		attr.Bits |= unix.PerfBitExcludeCallchainKernel
	}
	if config.Event.Flags&ExcludeUser != 0 {
		attr.Bits |= unix.PerfBitExcludeCallchainUser
	}
	attr.Clockid = unix.CLOCK_MONOTONIC
	// Every published record crosses this byte watermark, including loss or
	// throttle records. Sample-count wakeups would only count samples.
	attr.Wakeup = 1
	return attr, nil
}

// OpenSampler acquires one disabled sampling event and its writable forward
// ring. Sample and throttle timestamps use Linux CLOCK_MONOTONIC. The caller
// owns the sampler and must close it. Invalid settings match os.ErrInvalid.
// Direct syscall errors preserve Linux errno. If Go cannot register the
// descriptor for polling, the error matches os.ErrNoDeadline. OpenSampler
// releases any acquired resources on failure.
func OpenSampler(target Target, config SamplingConfig) (*Sampler, error) {
	return openSampler(target, config, nil)
}

func openSampler(target Target, config SamplingConfig, registers *RegisterConfig) (*Sampler, error) {
	pid, cpu, err := target.coordinates()
	if err != nil {
		return nil, os.NewSyscallError("perf_event_open", err)
	}

	fields := config.Fields
	if registers != nil {
		config.Fields &^= registerFields
	}
	attr, err := config.attributes()
	if err != nil {
		return nil, os.NewSyscallError("perf_event_open", err)
	}

	pages := config.RingPages
	if pages == 0 {
		pages = 8
	}
	validPages := pages > 0 && pages <= MaxRingPages && pages&(pages-1) == 0
	if !validPages {
		return nil, os.NewSyscallError("perf_event_open", os.ErrInvalid)
	}

	var fd int
	if registers == nil {
		fd, err = openEvent(attr, pid, cpu, -1, unix.PERF_ATTR_SIZE_VER3)
	} else {
		attr.Sample_type = uint64(fields)
		fd, err = registers.open(attr, pid, cpu)
	}
	if err != nil {
		return nil, err
	}

	return newSampler(fd, pages, fields)
}

func newSampler(fd, pages int, fields SampleFields) (*Sampler, error) {
	file, err := openSamplerFile(fd)
	if err != nil {
		return nil, err
	}

	ring, err := mapRecordRing(fd, pages)
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}

	return &Sampler{file: file, ring: ring, fd: fd, fields: fields}, nil
}

// Sampler owns a disabled or enabled sampling event and its record ring. Its
// methods are safe for concurrent use. Readers share one consumption position.
// Use it through a pointer and do not copy it after first use. A zero sampler
// reports os.ErrInvalid. After Close begins, reads and event controls report
// os.ErrClosed. Close can retry a failed unmap.
type Sampler struct {
	file    *os.File
	ring    recordRing
	fd      int
	fields  SampleFields
	mu      sync.Mutex
	closeMu sync.Mutex
	closed  bool
}

// Enable starts or resumes producing records.
func (s *Sampler) Enable() error {
	return s.control(unix.PERF_EVENT_IOC_ENABLE)
}

// Disable stops sampling and leaves queued records available to read.
func (s *Sampler) Disable() error {
	return s.control(unix.PERF_EVENT_IOC_DISABLE)
}

// ID returns the kernel event ID.
func (s *Sampler) ID() (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.stateError(); err != nil {
		return 0, err
	}

	return eventID(s.fd)
}

// TryReadRecord consumes the next available whole record without waiting for
// the kernel. An empty ring returns a zero record, false, and nil. This method
// ignores the read deadline and follows [Sampler.ReadRecord]'s decode rules.
func (s *Sampler) TryReadRecord() (Record, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.stateError(); err != nil {
		return Record{}, false, err
	}

	return s.ring.read(s.fields)
}

// ReadRecord consumes the next whole record in ring order, waiting if needed.
// [Sampler.SetReadDeadline] and [Sampler.Close] can interrupt it. Target exit
// or a disabled event can leave the ring empty indefinitely. Use
// [Sampler.TryReadRecord] to drain already queued records without waiting.
//
// An inconsistent record boundary or overrun matches EIO or EOVERFLOW,
// respectively, and leaves the consumer position unchanged. A complete record
// with an invalid body is consumed and reports the decoder error.
func (s *Sampler) ReadRecord() (Record, error) {
	if s.file == nil {
		return Record{}, os.ErrInvalid
	}

	conn, err := s.file.SyscallConn()
	if err != nil {
		return Record{}, err
	}

	var (
		record  Record
		readErr error
	)
	err = conn.Read(func(uintptr) bool {
		var ready bool
		record, ready, readErr = s.TryReadRecord()
		return ready || readErr != nil
	})
	if err != nil {
		// RawConn.Read can return Go's private file-closing error.
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed {
			return Record{}, os.ErrClosed
		}

		return Record{}, err
	}
	return record, readErr
}

// SetReadDeadline sets the deadline for current and future ReadRecord calls.
// A zero time clears it. Expiry matches os.ErrDeadlineExceeded.
func (s *Sampler) SetReadDeadline(deadline time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.stateError(); err != nil {
		return err
	}

	return s.file.SetReadDeadline(deadline)
}

// Close interrupts blocked reads, releases the descriptor, and unmaps the
// ring. Records returned earlier remain valid. If the first unmap fails, Close
// attempts to disable the event before closing its descriptor and reports any
// cleanup errors together. Retry Close to release the remaining mapping.
// After the mapping is released, subsequent calls report os.ErrClosed.
func (s *Sampler) Close() error {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()

	if s.file == nil {
		return os.ErrInvalid
	}
	if s.ring.mapping == nil {
		return os.ErrClosed
	}

	s.mu.Lock()
	closeFile := !s.closed
	s.closed = true
	s.mu.Unlock()

	if err := s.ring.unmap(); err != nil {
		if !closeFile {
			return err
		}

		// The surviving mapping keeps the event alive after descriptor close.
		disableErr := os.NewSyscallError("PERF_EVENT_IOC_DISABLE", unix.IoctlSetInt(s.fd, unix.PERF_EVENT_IOC_DISABLE, 0))
		return errors.Join(err, disableErr, s.file.Close())
	}

	s.ring = recordRing{}
	if closeFile {
		// File.Close wakes RawConn.Read and can wait for a callback that takes s.mu.
		return s.file.Close()
	}
	return nil
}

func (s *Sampler) control(request uint) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.stateError(); err != nil {
		return err
	}

	return os.NewSyscallError("perf_event ioctl", unix.IoctlSetInt(s.fd, request, 0))
}

// stateError requires s.mu.
func (s *Sampler) stateError() error {
	if s.file == nil {
		return os.ErrInvalid
	}
	if s.closed {
		return os.ErrClosed
	}
	return nil
}

func mapRecordRing(fd, pages int) (recordRing, error) {
	pageSize := os.Getpagesize()
	length := (1 + pages) * pageSize
	mapping, err := unix.Mmap(fd, 0, length, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		return recordRing{}, os.NewSyscallError("perf_event mmap", err)
	}

	page := mapping[:pageSize]
	metadata := (*unix.PerfEventMmapPage)(unsafe.Pointer(&page[0]))
	data := mapping[pageSize:]
	// Linux 7.0 puts the data pages immediately after the user page.
	if metadata.Data_offset != uint64(len(page)) || metadata.Data_size != uint64(len(data)) {
		return recordRing{}, errors.Join(os.NewSyscallError("perf_event mmap layout", unix.EIO), os.NewSyscallError("perf_event munmap", unix.Munmap(mapping)))
	}

	return recordRing{mapping: mapping, data: data, metadata: metadata}, nil
}

type recordRing struct {
	metadata *unix.PerfEventMmapPage
	mapping  []byte
	data     []byte
}

// read runs under the sampler lock. Go's atomic load acquires the published
// head before reading bytes. Its atomic store releases those bytes before the
// kernel can reuse them. Unsigned subtraction preserves counter rollover.
func (ring *recordRing) read(fields SampleFields) (Record, bool, error) {
	tail := atomic.LoadUint64(&ring.metadata.Data_tail)
	head := atomic.LoadUint64(&ring.metadata.Data_head)
	available := head - tail
	if available == 0 {
		return Record{}, false, nil
	}
	if available > uint64(len(ring.data)) {
		return Record{}, false, os.NewSyscallError("perf_event ring", unix.EOVERFLOW)
	}
	if available < recordHeaderSize {
		return Record{}, false, os.NewSyscallError("perf_event ring header", unix.EIO)
	}

	var header [recordHeaderSize]byte
	ring.copyAt(header[:], tail)
	size := binary.NativeEndian.Uint16(header[6:])
	if size < recordHeaderSize || uint64(size) > available {
		return Record{}, false, os.NewSyscallError("perf_event ring size", unix.EIO)
	}

	data := make([]byte, int(size))
	ring.copyAt(data, tail)
	atomic.StoreUint64(&ring.metadata.Data_tail, tail+uint64(size))

	record, err := decodeRecord(data, fields)
	if err != nil {
		return Record{}, false, err
	}
	return record, true, nil
}

func (ring *recordRing) copyAt(destination []byte, position uint64) {
	offset := position & (uint64(len(ring.data)) - 1)
	n := copy(destination, ring.data[offset:])
	copy(destination[n:], ring.data)
}

func (ring *recordRing) unmap() error {
	return os.NewSyscallError("perf_event munmap", unix.Munmap(ring.mapping))
}

// openSamplerFile consumes fd and verifies runtime poller registration.
func openSamplerFile(fd int) (*os.File, error) {
	if err := unix.SetNonblock(fd, true); err != nil {
		return nil, errors.Join(os.NewSyscallError("perf_event nonblock", err), os.NewSyscallError("perf_event close", unix.Close(fd)))
	}

	file := os.NewFile(uintptr(fd), "perf_event")
	if err := file.SetReadDeadline(time.Time{}); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}
