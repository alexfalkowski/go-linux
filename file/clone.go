//go:build linux

package file

import (
	"os"

	"golang.org/x/sys/unix"
)

// Clone reflinks the data of source into destination at byte zero using
// [FICLONE]. The files must be regular files on the same filesystem. Open source
// for reading and destination for writing without append mode. Use an empty
// destination for a working copy with the same size as source. A successful
// clone leaves any existing destination data beyond the cloned range in place.
//
// Both files are borrowed and their offsets are preserved. The filesystem
// keeps subsequent writes to shared data private to the file being written.
// The caller owns synchronization and publication of the destination.
//
// A nil or zero file matches os.ErrInvalid, and a closed file matches
// os.ErrClosed. Errors use *os.LinkError and preserve errno. Clone may block
// and returns the kernel error when the filesystem cannot clone the data.
//
// [FICLONE]: https://man7.org/linux/man-pages/man2/FICLONERANGE.2const.html
func Clone(source, destination *os.File) error {
	invalidSource := source == nil || *source == (os.File{})
	invalidDestination := destination == nil || *destination == (os.File{})
	if invalidSource || invalidDestination {
		return &os.LinkError{Op: "ficlone", Err: os.ErrInvalid}
	}

	borrowDestination := func(sourceFD int) error {
		clone := func(destinationFD int) error {
			return unix.IoctlFileClone(destinationFD, sourceFD)
		}
		return control(destination, clone)
	}
	if err := control(source, borrowDestination); err != nil {
		return &os.LinkError{Op: "ficlone", Old: source.Name(), New: destination.Name(), Err: err}
	}
	return nil
}
