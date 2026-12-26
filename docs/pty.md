# 🖥️ pty

`github.com/alexfalkowski/go-linux/v7/pty` acquires a matched pseudoterminal
pair on the [supported Linux kernel](support.md). Use the slave for a child's
standard streams and the master to exchange terminal data with the child.

## Attach a child

Use `master, slave, err := pty.OpenWithSize(pty.Size{Rows: 24, Columns: 80})`
to set the window size before starting a child. If sizing fails, the call
closes both files. Use `pty.Open()` to keep the default size.

On success, both files are read-write, blocking, and close-on-exec.
Close each independently. After starting a child, close the parent's copy
of the slave so the master can observe hangup when the child's last slave
descriptor closes.

Assign `slave` to an `exec.Cmd`'s `Stdin`, `Stdout`, and `Stderr` for
combined terminal I/O. To also make it the child's controlling terminal,
set `cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}`
before `cmd.Start()`. Here `Ctty: 0` selects the child's stdin. The caller
reads and writes the master and calls `cmd.Wait()` to reap the child.
Terminal settings govern echo, line buffering, and newline translation.
Linux may report `EIO` on master reads after the last slave closes.

`Open` needs a usable `/dev/ptmx` backed by devpts. It unlocks the slave and
opens it through the master descriptor with `TIOCGPTPEER`, even when the
slave has no accessible path in the caller's mount namespace. Errors retain
the underlying errno, and acquisition failures close all intermediate
descriptors. [Linux PTY peer ioctl](https://man7.org/linux/man-pages/man2/TIOCGPTPEER.2const.html)

## Set the terminal size

Call `pty.SetSize(master, pty.Size{Rows: 24, Columns: 80})` before starting the
child or whenever the display size changes. Either end updates the common
size. The optional pixel dimensions are passed as supplied, with zero for
unspecified dimensions. Linux sends `SIGWINCH` to the foreground process
group when the size changes. The file stays caller-owned. [Linux window-size ioctls](https://man7.org/linux/man-pages/man2/TIOCSWINSZ.2const.html)

See the [GoDoc example](../pty/example_test.go) for acquiring, sizing, and
exchanging data through a pair.

## Verification and prerequisites

Run `make specs package=pty` on a Linux host with a usable devpts multiplexer
and permitted terminal ioctls. For hidden peer-path coverage, use
`make specs package=pty profile=namespaces` on a host that permits mapped
user and mount namespaces, or use the [namespace container launcher](verification.md#namespace-verification).
