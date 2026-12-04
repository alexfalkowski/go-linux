//go:build linux

package bpf

import (
	"fmt"
	"iter"
	"os"
	"slices"
	"sync"

	"github.com/cilium/ebpf"
	"golang.org/x/sys/unix"
)

// UpdateMode controls whether a map update may insert or replace an entry.
type UpdateMode uint8

// Upsert inserts a missing entry or replaces an existing one. It is the zero mode.
const Upsert UpdateMode = unix.BPF_ANY

// Insert requires a missing key. Arrays have no missing keys within their bounds.
const Insert UpdateMode = unix.BPF_NOEXIST

// Replace requires an existing key.
const Replace UpdateMode = unix.BPF_EXIST

// MapLayout describes the key and value records declared by the loaded ELF.
type MapLayout struct {
	// KeySize is the size of a key in bytes.
	KeySize int
	// ValueSize is the size of one value in bytes, before any per-CPU padding.
	ValueSize int
	// MaxEntries is the map capacity.
	MaxEntries uint32
	// CPUs is zero for ordinary maps. For per-CPU maps it is the number of
	// possible logical CPUs, including CPUs that are currently offline.
	CPUs int
}

// Map owns one reference to a kernel map. Methods are safe concurrently, but
// multiple calls do not form a snapshot or transaction. Do not copy it after
// first use. Its zero value returns os.ErrInvalid. Valid operations after
// Close return os.ErrClosed. Callers own all returned keys and values.
type Map struct {
	native *ebpf.Map
	layout MapLayout
	mu     sync.Mutex
	closed bool
}

// Layout reports the acquired map's fixed record sizes and capacity.
func (m *Map) Layout() (MapLayout, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.state(); err != nil {
		return MapLayout{}, err
	}
	return m.layout, nil
}

// Lookup returns the value of key in an ordinary map. Missing keys match
// ENOENT, and a wrong key size or a per-CPU layout matches os.ErrInvalid.
func (m *Map) Lookup(key []byte) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.checkKey(key); err != nil {
		return nil, err
	}
	if m.layout.CPUs != 0 {
		return nil, os.ErrInvalid
	}
	return m.lookup(key)
}

// LookupPerCPU returns one value per possible CPU, in logical CPU order.
// Values contain exactly Layout.ValueSize bytes each. Missing keys match
// ENOENT. A wrong key size or an ordinary layout matches os.ErrInvalid.
func (m *Map) LookupPerCPU(key []byte) ([][]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.checkKey(key); err != nil {
		return nil, err
	}
	if m.layout.CPUs == 0 {
		return nil, os.ErrInvalid
	}
	values := make([][]byte, m.layout.CPUs)
	if err := m.native.Lookup(key, values); err != nil {
		return nil, err
	}
	return values, nil
}

// Update writes one value to an ordinary map. The ELF determines the required
// key and value sizes. Unknown modes, wrong sizes, and per-CPU layouts match
// os.ErrInvalid. Linux enforces key existence, permissions, and capacity.
func (m *Map) Update(key, value []byte, mode UpdateMode) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.checkKey(key); err != nil {
		return err
	}
	wrongLayout := m.layout.CPUs != 0 || len(value) != m.layout.ValueSize
	if wrongLayout || mode > Replace {
		return os.ErrInvalid
	}
	return m.native.Update(key, value, ebpf.MapUpdateFlags(mode))
}

// UpdatePerCPU writes one value for each possible CPU, in logical CPU order.
// Each value must have exactly Layout.ValueSize bytes. Supply every CPU
// slot, including offline CPUs. Update's key, mode, and kernel errors apply.
func (m *Map) UpdatePerCPU(key []byte, values [][]byte, mode UpdateMode) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.checkKey(key); err != nil {
		return err
	}
	wrongLayout := m.layout.CPUs == 0 || len(values) != m.layout.CPUs
	if wrongLayout || mode > Replace {
		return os.ErrInvalid
	}
	for cpu, value := range values {
		if len(value) != m.layout.ValueSize {
			return fmt.Errorf("CPU %d value size: %w", cpu, os.ErrInvalid)
		}
	}
	return m.native.Update(key, values, ebpf.MapUpdateFlags(mode))
}

// Delete removes an entry from a hash map, including a per-CPU hash.
// Missing keys match ENOENT. Linux rejects deletion from an array with EINVAL.
func (m *Map) Delete(key []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.checkKey(key); err != nil {
		return err
	}
	return m.native.Delete(key)
}

// Keys returns a synchronous key iteration in unspecified order. A pass
// starts when iterated and releases the map lock before each yield. Kernel
// or concurrent updates can omit or repeat keys. If traversal would exceed
// the map's capacity, it ends with EAGAIN. A close or other failure during
// traversal is yielded once. Iteration stops immediately on an early break.
func (m *Map) Keys() iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		var cursor []byte
		for count := uint32(0); ; count++ {
			next, err := m.nextKey(cursor)
			if err != nil {
				yield(nil, err)
				return
			}
			if next == nil {
				return
			}
			if count == m.layout.MaxEntries {
				yield(nil, unix.EAGAIN)
				return
			}
			cursor = next
			if !yield(slices.Clone(next), nil) {
				return
			}
		}
	}
}

// Close releases this map reference. Programs and other owners can keep the
// map alive. Subsequent Close calls return os.ErrClosed.
func (m *Map) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.state(); err != nil {
		return err
	}
	err := m.native.Close()
	m.native = nil
	m.closed = true
	return err
}

func (m *Map) state() error {
	if m.closed {
		return os.ErrClosed
	}
	if m.native == nil {
		return os.ErrInvalid
	}
	return nil
}

func (m *Map) checkKey(key []byte) error {
	if err := m.state(); err != nil {
		return err
	}
	if len(key) != m.layout.KeySize {
		return os.ErrInvalid
	}
	return nil
}

func (m *Map) lookup(key []byte) ([]byte, error) {
	value, err := m.native.LookupBytes(key)
	if err != nil {
		return nil, err
	}
	if value == nil {
		return nil, unix.ENOENT
	}
	return value, nil
}

func (m *Map) nextKey(cursor []byte) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.state(); err != nil {
		return nil, err
	}
	if cursor == nil {
		return m.native.NextKeyBytes(nil)
	}
	return m.native.NextKeyBytes(cursor)
}

func acquireMap(source *ebpf.Map) (*Map, error) {
	layout := MapLayout{
		KeySize: int(source.KeySize()), ValueSize: int(source.ValueSize()), MaxEntries: source.MaxEntries(),
	}
	switch source.Type() {
	case ebpf.Hash, ebpf.Array:
	case ebpf.PerCPUHash, ebpf.PerCPUArray:
		cpus, err := ebpf.PossibleCPU()
		if err != nil {
			return nil, err
		}
		layout.CPUs = cpus
	default:
		return nil, unix.EOPNOTSUPP
	}
	native, err := cloneReference(source, ebpf.NewMapFromFD)
	if err != nil {
		return nil, err
	}
	return &Map{native: native, layout: layout}, nil
}
