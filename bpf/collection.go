//go:build linux

package bpf

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"

	"github.com/cilium/ebpf"
	"golang.org/x/sys/unix"
)

// Load reads a compiled ELF through reader and loads its collection. It borrows
// the reader for the call. Load rejects automatic pinning, attaches no programs,
// and releases partially loaded maps and programs on failure. If the loader
// acquires a delegated BPF token, it caches that descriptor until process exit,
// including after a failed load. A kernel verifier rejection may include a
// [VerifierError] in its error chain.
func Load(reader io.ReaderAt) (*Collection, error) {
	if reader == nil {
		return nil, os.ErrInvalid
	}
	spec, err := ebpf.LoadCollectionSpecFromReader(reader)
	if err != nil {
		return nil, fmt.Errorf("read BPF ELF: %w", err)
	}
	for name, mapSpec := range spec.Maps {
		if mapSpec.Pinning != ebpf.PinNone {
			return nil, fmt.Errorf("map %q requests pinning: %w", name, os.ErrInvalid)
		}
	}

	// The ELF data-section maps already contain the initial values. Omit the
	// unused userspace variable views, whose mappings otherwise live until GC.
	spec.Variables = nil
	collection, err := ebpf.NewCollection(spec)
	if err != nil {
		if verifier, ok := errors.AsType[*ebpf.VerifierError](err); ok {
			return nil, &VerifierError{message: err.Error(), cause: verifier.Cause, log: verifier.Log}
		}
		return nil, fmt.Errorf("load BPF collection: %w", err)
	}
	return &Collection{collection: collection}, nil
}

// VerifierError reports a failed load with the available Linux verifier log.
// Unwrap preserves the cause reported by the loader. Some CO-RE relocation
// and kernel function diagnostics replace the kernel errno.
type VerifierError struct {
	message string
	cause   error
	log     []string
}

// Error reports the load failure and the verifier's summary.
func (e *VerifierError) Error() string {
	return e.message
}

// Unwrap returns the underlying verifier failure.
func (e *VerifierError) Unwrap() error {
	return e.cause
}

// Log returns a copy of the available verifier log lines.
func (e *VerifierError) Log() []string {
	return slices.Clone(e.log)
}

// Collection owns the programs and maps from a single ELF load. Its methods
// are safe concurrently. Do not copy it after first use. Its zero value owns
// nothing and methods on it return os.ErrInvalid. A closed collection returns
// os.ErrClosed on valid operations.
type Collection struct {
	collection *ebpf.Collection
	mu         sync.Mutex
	closed     bool
}

// Program acquires an independently owned program by symbol name. A missing
// symbol matches os.ErrNotExist. Closing either owner leaves the other open.
func (c *Collection) Program(name string) (*Program, error) {
	if name == "" {
		return nil, os.ErrInvalid
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.state(); err != nil {
		return nil, err
	}
	program, found := c.collection.Programs[name]
	if !found {
		return nil, fmt.Errorf("program %q: %w", name, os.ErrNotExist)
	}
	owned, err := cloneReference(program, ebpf.NewProgramFromFD)
	if err != nil {
		return nil, fmt.Errorf("acquire program %q: %w", name, err)
	}
	return &Program{program: owned}, nil
}

// Map acquires an independently owned hash, array, per-CPU hash, or per-CPU
// array map by symbol name. A missing symbol matches os.ErrNotExist and
// other map types match EOPNOTSUPP. Closing either owner leaves the other
// open. Their references see the same map contents.
func (c *Collection) Map(name string) (*Map, error) {
	if name == "" {
		return nil, os.ErrInvalid
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.state(); err != nil {
		return nil, err
	}
	source, found := c.collection.Maps[name]
	if !found {
		return nil, fmt.Errorf("map %q: %w", name, os.ErrNotExist)
	}
	acquired, err := acquireMap(source)
	if err != nil {
		return nil, fmt.Errorf("acquire map %q: %w", name, err)
	}
	return acquired, nil
}

// Close releases the collection references. Acquired maps, programs, and
// links retain their own kernel references. Keep the collection open while
// a program relies on tail-call entries in one of its program arrays.
func (c *Collection) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.state(); err != nil {
		return err
	}
	c.collection.Close()
	c.collection = nil
	c.closed = true
	return nil
}

func (c *Collection) state() error {
	if c.closed {
		return os.ErrClosed
	}
	if c.collection == nil {
		return os.ErrInvalid
	}
	return nil
}

type collectionMember[T any] interface {
	FD() int
	Clone() (*T, error)
}

// cloneReference runs under the collection lock. Clone normally needs only
// fcntl, even when the caller can no longer query BPF object metadata.
func cloneReference[T any](source collectionMember[T], adopt func(int) (*T, error)) (*T, error) {
	owned, err := source.Clone()
	if err != nil {
		if _, ok := errors.AsType[unix.Errno](err); ok {
			return nil, err
		}
		// v0.22 renders the fcntl errno as text. A BTF-backed program can
		// free its first duplicate when the second fails, so retrying can
		// turn EMFILE into an unrelated metadata-query error.
		for cause := err; cause != nil; cause = errors.Unwrap(cause) {
			if cause.Error() == "can't dup fd: "+unix.EMFILE.Error() {
				return nil, os.NewSyscallError("fcntl F_DUPFD_CLOEXEC", unix.EMFILE)
			}
		}
		// Cilium v0.22 formats failed fcntl calls as text. Retry the duplicate
		// directly for its errno. If a slot became available, adopt consumes
		// the new descriptor even on failure. BPF reserves descriptor zero.
		fd, err := unix.FcntlInt(uintptr(source.FD()), unix.F_DUPFD_CLOEXEC, 1)
		if err != nil {
			return nil, os.NewSyscallError("fcntl F_DUPFD_CLOEXEC", err)
		}
		return adopt(fd)
	}
	return owned, nil
}
