//go:build linux

package pty

import (
	"os"

	"github.com/alexfalkowski/go-linux/v7/file"
	"golang.org/x/sys/unix"
)

// Size holds terminal dimensions. SetSize passes each field to Linux as
// supplied, including zero values.
type Size struct {
	// Rows is the height in character cells.
	Rows uint16
	// Columns is the width in character cells.
	Columns uint16
	// WidthPixels is the optional width in pixels. Zero leaves it unspecified.
	WidthPixels uint16
	// HeightPixels is the optional height in pixels. Zero leaves it unspecified.
	HeightPixels uint16
}

// SetSize updates the terminal's window size using [TIOCSWINSZ]. Either end of
// a pseudoterminal can set the shared size. On change, Linux signals the
// terminal's foreground process group with SIGWINCH, if there is one.
//
// SetSize borrows terminal. A nil or zero file matches os.ErrInvalid, and a
// closed file matches os.ErrClosed. Errors preserve errno, such as ENOTTY
// for a regular file.
//
// [TIOCSWINSZ]: https://man7.org/linux/man-pages/man2/TIOCSWINSZ.2const.html
func SetSize(terminal *os.File, size Size) error {
	const operation = "TIOCSWINSZ"
	if file.IsNilOrZero(terminal) {
		return &os.PathError{Op: operation, Err: os.ErrInvalid}
	}

	conn, err := terminal.SyscallConn()
	if err != nil {
		return err
	}

	dimensions := unix.Winsize{
		Row:    size.Rows,
		Col:    size.Columns,
		Xpixel: size.WidthPixels,
		Ypixel: size.HeightPixels,
	}
	var ioctlErr error
	err = conn.Control(func(fd uintptr) {
		ioctlErr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &dimensions)
	})
	if err != nil {
		err = os.ErrClosed
	} else {
		err = ioctlErr
	}
	if err != nil {
		return &os.PathError{Op: operation, Path: terminal.Name(), Err: err}
	}

	return nil
}
