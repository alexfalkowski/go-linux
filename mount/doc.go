//go:build linux

// Package mount provides filesystem configuration, mount operations, and
// structured mount discovery.
//
// Open acquires a Config. Supply parameters using SetFlag, SetString, SetBinary,
// SetPath, and SetFile. Create prepares the filesystem, and Mount acquires a
// detached Handle. Pick acquires a Config for Reconfigure on a mounted
// filesystem. Clone independently acquires a detached copy of an existing
// tree. Handle methods set restrictions, access-time policies, propagation,
// and ID mappings. Attach makes a mount visible and Unmount removes it.
// PivotRoot activates a prepared mount as the root of an isolated namespace.
// Fchroot sets the filesystem root for path resolution from an open directory.
// Callers must close each owned Config and Handle.
// Closing an attached handle does not unmount it. Failed acquisitions return
// nil and retain no newly acquired descriptor; borrowed inputs remain open.
//
// List pages through unique mount IDs. Stat, StatFile, and Handle.Info
// observe mount details and report which fields Linux supplied. Each call
// makes an independent observation.
//
// Callers supply namespace isolation, capabilities, path policy, and unmount
// orchestration. Mount mutations require applicable CAP_SYS_ADMIN and
// filesystem support. Fchroot requires CAP_SYS_CHROOT. Discovery follows
// kernel visibility and permission checks. Config failures can include kernel
// diagnostics in an Error without losing errno identity. No syscall deadline,
// cancellation, or transaction is promised.
package mount
