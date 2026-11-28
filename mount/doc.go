//go:build linux

// Package mount provides filesystem configuration, mount operations, and
// structured mount discovery on Linux 7.0+.
//
// Open acquires a Config. SetFlag and SetString configure it, Create prepares
// the filesystem, and Mount acquires a detached Handle. Clone independently
// acquires a detached copy of an existing tree. SetAttributes and Attach are
// explicit operations. Stat and Attributes inspect the current mount. Callers
// own both resources and must close each one. Unmount removes an attachment.
// Closing an attached handle does not unmount it. Failed acquisitions return
// nil and retain no newly acquired descriptor; borrowed inputs remain open.
//
// List pages through unique mount IDs. Stat, StatFile, and Handle.Info
// observe mount details and report which fields Linux supplied. Each call
// makes an independent observation.
//
// Callers supply namespace isolation, capabilities, path policy, and unmount
// orchestration. Mutations require applicable CAP_SYS_ADMIN and filesystem
// support. Discovery follows kernel visibility and permission checks. Config
// failures can include kernel diagnostics in an Error without losing errno
// identity. No syscall deadline, cancellation, or transaction is promised.
package mount
