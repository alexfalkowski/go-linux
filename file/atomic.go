//go:build linux

package file

import (
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// WriteAtomicAt writes one buffer with Linux RWF_ATOMIC torn-write protection.
// Open f for direct I/O and use [Stat] with [MaskAtomicWrite] and
// [MaskDirectIOAlignment] to query the file's size and alignment requirements.
// The length must be a power of two and the offset a multiple of the length.
// Use synchronous I/O or an explicit synchronization operation for durability.
//
// The call borrows f, preserves its current offset, and uses the supplied
// offset even when the descriptor has O_APPEND. A nil or zero file, an empty
// buffer, or a negative offset matches os.ErrInvalid. Linux checks alignment,
// support, and file limits. Errors wrap os.PathError and preserve errno. A
// short write reports its byte count and io.ErrShortWrite. The call may block
// and issues a single write without fallback or retry.
func WriteAtomicAt(f *os.File, data []byte, offset int64) (int, error) {
	const op = "pwritev2"
	if f == nil || *f == (os.File{}) {
		return 0, &os.PathError{Op: op, Err: os.ErrInvalid}
	}
	if len(data) == 0 || offset < 0 {
		return 0, &os.PathError{Op: op, Path: f.Name(), Err: os.ErrInvalid}
	}

	var written int
	err := control(f, func(fd int) error {
		var err error
		written, err = unix.Pwritev2(fd, [][]byte{data}, offset, unix.RWF_ATOMIC|unix.RWF_NOAPPEND)
		return err
	})
	if err != nil {
		return 0, &os.PathError{Op: op, Path: f.Name(), Err: err}
	}
	if written != len(data) {
		return written, &os.PathError{Op: op, Path: f.Name(), Err: io.ErrShortWrite}
	}
	return written, nil
}
