//go:build linux

// Package pidfd owns Linux process descriptors for signaling, exit observation,
// eligible child reaping, and file duplication. It requires permitted pidfd,
// pidfs inspection, eventfd, poll, and waitid operations.
//
// OpenProcess borrows an os.Process to acquire an independently owned handle.
// Open acquires a numeric PID; Adopt consumes an existing close-on-exec pidfd
// even on failure. Acquiring a PID can race with PID reuse. Acquired handles
// retain their process identity and must be closed deterministically.
//
// WaitReady observes one process exit. Process.Register observes exits alongside
// other epoll sources. Wait consumes an eligible child's
// exit status and preserves ECHILD for non-children and external-reaper races.
// Keep reaping with exec.Cmd.Wait for children managed by os/exec. os.Process
// already supplies ordinary process management. This package adds independent
// descriptor ownership and close-interruptible waits. Each blocked WaitReady
// can occupy an OS thread in poll. Use an epoll wait for a bounded wait across
// registered sources.
//
// DuplicateFile acquires an owned os.File for a known file number in the target.
// Linux applies ptrace permissions and security policy to each acquisition.
//
// See [pidfd_open(2)], [pidfd_send_signal(2)], [waitid(2)], and [pidfd_getfd(2)].
//
// [pidfd_open(2)]: https://man7.org/linux/man-pages/man2/pidfd_open.2.html
// [pidfd_send_signal(2)]: https://man7.org/linux/man-pages/man2/pidfd_send_signal.2.html
// [waitid(2)]: https://man7.org/linux/man-pages/man2/waitid.2.html
// [pidfd_getfd(2)]: https://man7.org/linux/man-pages/man2/pidfd_getfd.2.html
package pidfd
