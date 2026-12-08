//go:build linux

package mapping

import (
	"os"
	"sync"
	"sync/atomic"
	"unsafe"
)

// Of returns an owner's layout for use by its native range operations.
func Of(owner interface{ mappingLayout() *Layout }) *Layout {
	return owner.mappingLayout()
}

// NewOwner records the initial mapping before it is published to callers.
func NewOwner(data []byte) Owner {
	return Owner{layout: Layout{data: data}}
}

// Owner embeds the internal layout without adding methods to the public owner.
type Owner struct {
	layout Layout
}

func (o *Owner) mappingLayout() *Layout {
	return &o.layout
}

// Layout serializes changes to the owner's address and size with range ioctls.
// Reading a range and forgetting it are independent of the layout lock so a
// userfaultfd reader or close can release a blocked mapping syscall.
type Layout struct {
	ranges map[*Range]struct{}
	data   []byte
	// Mutex protects changes to the mapping and is held across range ioctls.
	sync.Mutex
	rangesMu sync.Mutex
}

// Bytes returns the current view. Callers hold the layout lock or the region
// mutex. The owner holds both when changing the view.
func (l *Layout) Bytes() []byte {
	return l.data
}

// BeginChange marks the layout unavailable for resolving event addresses.
// Each handler can finish matching an already-consumed fault to its range
// before that range changes. Callers hold the layout lock through EndChange.
func (l *Layout) BeginChange() {
	l.rangesMu.Lock()
	defer l.rangesMu.Unlock()

	for r := range l.ranges {
		r.eventMu.Lock()
		start, length, _ := r.Bounds()
		r.bounds.Store(&bounds{start: start, length: length, changing: true})
		r.eventMu.Unlock()
	}
}

// Track creates a range while the caller holds the layout lock. Its handler
// holds eventMu during each nonblocking event read and range lookup.
func (l *Layout) Track(start, length uint64, move MovePolicy, eventMu *sync.Mutex) *Range {
	r := &Range{move: move, eventMu: eventMu}
	r.bounds.Store(&bounds{start: start, length: length})

	l.rangesMu.Lock()
	if l.ranges == nil {
		l.ranges = make(map[*Range]struct{})
	}
	l.ranges[r] = struct{}{}
	l.rangesMu.Unlock()
	return r
}

// Forget ends layout updates for a registration that its handler retired.
func (l *Layout) Forget(r *Range) {
	l.rangesMu.Lock()
	delete(l.ranges, r)
	l.rangesMu.Unlock()
}

// EndChange publishes the resulting bounds. On error current is the original
// mapping. Ranges reaching the old end inherit a VMA's expanded tail.
func (l *Layout) EndChange(current []byte) {
	previous := l.data
	l.data = current

	l.rangesMu.Lock()
	defer l.rangesMu.Unlock()
	if len(l.ranges) == 0 {
		return
	}

	page := uint64(os.Getpagesize()) //nolint:gosec // The system page size is positive.
	oldStart := uint64(uintptr(unsafe.Pointer(unsafe.SliceData(previous))))
	newStart := uint64(uintptr(unsafe.Pointer(unsafe.SliceData(current))))
	oldSize := (uint64(len(previous)) + page - 1) / page * page
	newSize := (uint64(len(current)) + page - 1) / page * page
	moved := oldStart != newStart

	for r := range l.ranges {
		start, length, _ := r.Bounds()
		offset := start - oldStart
		if offset >= newSize || (moved && r.move == DropOnMove) {
			r.bounds.Store(nil)
			delete(l.ranges, r)
			continue
		}
		if offset+length == oldSize {
			length = newSize - offset
		} else {
			length = min(length, newSize-offset)
		}
		r.bounds.Store(&bounds{start: newStart + offset, length: length})
	}
}

// MovePolicy describes whether a tracked range follows relocation.
type MovePolicy uint8

// DropOnMove ends tracking when the mapping moves.
const DropOnMove MovePolicy = 0

// FollowMove keeps tracking at the new address when the mapping moves.
const FollowMove MovePolicy = 1

// Range tracks the surviving part of a registered range. Its bounds are an
// atomic snapshot so notification reads can proceed during a layout change.
type Range struct {
	bounds  atomic.Pointer[bounds]
	eventMu *sync.Mutex
	move    MovePolicy
}

// Bounds returns the last published address and length. While a change is in
// progress, stable is false and those addresses may already have been reused.
// A zero length means the range was unmapped or its registration was lost.
func (r *Range) Bounds() (start, length uint64, stable bool) {
	if current := r.bounds.Load(); current != nil {
		return current.start, current.length, !current.changing
	}
	return 0, 0, true
}

type bounds struct {
	start, length uint64
	changing      bool
}
