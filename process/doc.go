//go:build linux

// Package process provides Linux child-subreaper controls and wait-any reaping
// for a dedicated worker supervisor or PID namespace init.
//
// Use os/exec for process startup, os/signal for signal handling, and pidfd for
// stable identity and signaling of an identified process. Assign one reaper
// for the lifetime of each child. Wait and TryWait can reap any eligible child
// of the calling process, including a direct child started through os/exec.
// Complete any Cmd.Wait calls for startup children before using wait-any and
// keep other managed commands in a separate process.
package process
