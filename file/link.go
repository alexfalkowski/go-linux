//go:build linux

package file

import (
	"os"

	"golang.org/x/sys/unix"
)

// Link creates a hard link to source at name using [linkat(2)] with
// AT_EMPTY_PATH. Use it to publish an inode opened with TempFile without
// Exclusive. Relative names use the current working directory. Use [LinkAt]
// to resolve name from an open directory.
//
// An existing destination returns EEXIST. A successful link survives closing
// source. The caller retains ownership of source on success and failure.
// The source and destination directory must be on the same mount. Linux requires
// the opener's credentials or CAP_DAC_READ_SEARCH in the opener's user namespace.
// Hard-link policy and destination permissions also apply.
//
// Nil or zero files match os.ErrInvalid. Closed files match os.ErrClosed.
// Errors are *os.LinkError values and preserve errno. The operation may block.
//
// [linkat(2)]: https://man7.org/linux/man-pages/man2/link.2.html
func Link(source *os.File, name string) error {
	if IsNilOrZero(source) {
		return &os.LinkError{Op: "linkat", New: name, Err: os.ErrInvalid}
	}

	publish := func(sourceFD int) error {
		return unix.Linkat(sourceFD, "", unix.AT_FDCWD, name, unix.AT_EMPTY_PATH)
	}
	if err := control(source, publish); err != nil {
		return &os.LinkError{Op: "linkat", Old: source.Name(), New: name, Err: err}
	}
	return nil
}

// LinkAt is like [Link] but resolves relative names from dir. Absolute names
// ignore the anchor during lookup. Both files must be live and remain
// caller-owned. Intermediate symlinks and .. can lead outside dir.
func LinkAt(source, dir *os.File, name string) error {
	if IsNilOrZero(source) {
		return &os.LinkError{Op: "linkat", New: name, Err: os.ErrInvalid}
	}
	if IsNilOrZero(dir) {
		return &os.LinkError{Op: "linkat", Old: source.Name(), New: name, Err: os.ErrInvalid}
	}

	borrowDirectory := func(sourceFD int) error {
		publish := func(dirFD int) error {
			return unix.Linkat(sourceFD, "", dirFD, name, unix.AT_EMPTY_PATH)
		}
		return control(dir, publish)
	}
	if err := control(source, borrowDirectory); err != nil {
		return &os.LinkError{Op: "linkat", Old: source.Name(), New: name, Err: err}
	}
	return nil
}
