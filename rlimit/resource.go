//go:build linux

package rlimit

import "golang.org/x/sys/unix"

// Resource selects a Linux limit. Zero selects [CPUTime].
type Resource uint32

// CPUTime limits consumed CPU time in seconds.
const CPUTime Resource = unix.RLIMIT_CPU

// FileSize limits the size, in bytes, to which the process can extend a file.
const FileSize Resource = unix.RLIMIT_FSIZE

// DataSize limits the process's data segment and applicable mappings in bytes.
const DataSize Resource = unix.RLIMIT_DATA

// StackSize limits the process stack in bytes and constrains exec arguments
// and environment size.
const StackSize Resource = unix.RLIMIT_STACK

// CoreSize limits core dump files in bytes. Linux can ignore it for piped dumps.
const CoreSize Resource = unix.RLIMIT_CORE

// ResidentSetSize selects the historical resident-set limit in bytes. Linux
// 7.0 retains this resource without enforcing it.
const ResidentSetSize Resource = unix.RLIMIT_RSS

// Processes limits tasks, including threads, for the real user ID. Linux
// exempts root and callers with certain capabilities.
const Processes Resource = unix.RLIMIT_NPROC

// OpenFiles limits the highest allocatable file descriptor to one less than
// the limit. It also bounds unprivileged descriptor passing in flight.
const OpenFiles Resource = unix.RLIMIT_NOFILE

// LockedMemory limits page-rounded locked memory in bytes.
const LockedMemory Resource = unix.RLIMIT_MEMLOCK

// AddressSpace limits virtual address space in bytes.
const AddressSpace Resource = unix.RLIMIT_AS

// FileLocks selects the historical combined file-lock and lease limit. Linux
// 7.0 retains this resource without enforcing it.
const FileLocks Resource = unix.RLIMIT_LOCKS

// PendingSignals limits queued signals for the real user ID.
const PendingSignals Resource = unix.RLIMIT_SIGPENDING

// MessageQueueBytes limits POSIX message queue accounting for the real user ID.
const MessageQueueBytes Resource = unix.RLIMIT_MSGQUEUE

// NicePriority limits how far a caller may lower its nice value without
// privilege. Linux calculates the lowest permitted nice value as 20 minus
// the soft limit.
const NicePriority Resource = unix.RLIMIT_NICE

// RealtimePriority limits the real-time scheduling priority an unprivileged
// caller may set.
const RealtimePriority Resource = unix.RLIMIT_RTPRIO

// RealtimeCPUTime limits continuous real-time CPU use between blocking
// system calls, in microseconds.
const RealtimeCPUTime Resource = unix.RLIMIT_RTTIME
