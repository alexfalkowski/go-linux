//go:build linux

package test

import "syscall"

// ErrArgumentListTooLong preserves Linux E2BIG for exact error assertions.
const ErrArgumentListTooLong = syscall.E2BIG

// ErrPermissionDenied preserves Linux EACCES for exact error assertions.
const ErrPermissionDenied = syscall.EACCES

// ErrAddressNotAvailable preserves Linux EADDRNOTAVAIL for exact error assertions.
const ErrAddressNotAvailable = syscall.EADDRNOTAVAIL

// ErrAddressInUse preserves Linux EADDRINUSE for exact error assertions.
const ErrAddressInUse = syscall.EADDRINUSE

// ErrTryAgain preserves Linux EAGAIN for exact error assertions.
const ErrTryAgain = syscall.EAGAIN

// ErrInterrupted preserves Linux EINTR for interrupted operation assertions.
const ErrInterrupted = syscall.EINTR

// ErrIO preserves Linux EIO for exact error assertions.
const ErrIO = syscall.EIO

// ErrWouldBlock preserves Linux EWOULDBLOCK for nonblocking lock contention.
const ErrWouldBlock = syscall.EWOULDBLOCK

// ErrBadDescriptor preserves Linux EBADF for exact error assertions.
const ErrBadDescriptor = syscall.EBADF

// ErrBadAddress preserves Linux EFAULT for exact error assertions.
const ErrBadAddress = syscall.EFAULT

// ErrBusy preserves Linux EBUSY for exact error assertions.
const ErrBusy = syscall.EBUSY

// ErrTextFileBusy preserves Linux ETXTBSY when write access conflicts with another operation.
const ErrTextFileBusy = syscall.ETXTBSY

// ErrCanceled preserves Linux ECANCELED for exact error assertions.
const ErrCanceled = syscall.ECANCELED

// ErrTimerExpired is the Linux ETIME errno for expiry of a kernel timer.
const ErrTimerExpired = syscall.ETIME

// ErrTimedOut preserves Linux ETIMEDOUT for native operation timeouts.
const ErrTimedOut = syscall.ETIMEDOUT

// ErrAlreadyInProgress preserves Linux EALREADY for cancellation races.
const ErrAlreadyInProgress = syscall.EALREADY

// ErrNoChild preserves Linux ECHILD for exact error assertions.
const ErrNoChild = syscall.ECHILD

// ErrConnectionRefused preserves Linux ECONNREFUSED for exact error assertions.
const ErrConnectionRefused = syscall.ECONNREFUSED

// ErrDeadlock preserves Linux EDEADLK for record-lock wait assertions.
const ErrDeadlock = syscall.EDEADLK

// ErrExists preserves Linux EEXIST for exact error assertions.
const ErrExists = syscall.EEXIST

// ErrFileTooLarge preserves Linux EFBIG for exact error assertions.
const ErrFileTooLarge = syscall.EFBIG

// ErrIllegalSeek preserves Linux ESPIPE for exact error assertions.
const ErrIllegalSeek = syscall.ESPIPE

// ErrInvalidArgument preserves Linux EINVAL for exact error assertions.
const ErrInvalidArgument = syscall.EINVAL

// ErrSymlinkLoop preserves Linux ELOOP for exact error assertions.
const ErrSymlinkLoop = syscall.ELOOP

// ErrTooManyOpenFiles preserves Linux EMFILE for exact error assertions.
const ErrTooManyOpenFiles = syscall.EMFILE

// ErrMessageTooLarge preserves Linux EMSGSIZE for exact error assertions.
const ErrMessageTooLarge = syscall.EMSGSIZE

// ErrNoData preserves Linux ENODATA for exact error assertions.
const ErrNoData = syscall.ENODATA

// ErrNoKey preserves Linux ENOKEY for missing or invalidated keys.
const ErrNoKey = syscall.ENOKEY

// ErrKeyExpired preserves Linux EKEYEXPIRED for expired keys.
const ErrKeyExpired = syscall.EKEYEXPIRED

// ErrKeyRevoked preserves Linux EKEYREVOKED for revoked keys.
const ErrKeyRevoked = syscall.EKEYREVOKED

// ErrNoDevice preserves Linux ENODEV for exact error assertions.
const ErrNoDevice = syscall.ENODEV

// ErrNoDeviceOrAddress preserves Linux ENXIO for an absent registration.
const ErrNoDeviceOrAddress = syscall.ENXIO

// ErrNetworkUnreachable preserves Linux ENETUNREACH for exact error assertions.
const ErrNetworkUnreachable = syscall.ENETUNREACH

// ErrNotExist preserves Linux ENOENT for exact error assertions.
const ErrNotExist = syscall.ENOENT

// ErrNotTerminal preserves Linux ENOTTY for terminal error assertions.
const ErrNotTerminal = syscall.ENOTTY

// ErrNoMemory preserves Linux ENOMEM for exact error assertions.
const ErrNoMemory = syscall.ENOMEM

// ErrNoSpace preserves Linux ENOSPC for exact error assertions.
const ErrNoSpace = syscall.ENOSPC

// ErrNoBufferSpace preserves Linux ENOBUFS for receive-queue loss assertions.
const ErrNoBufferSpace = syscall.ENOBUFS

// ErrNotDirectory preserves Linux ENOTDIR for exact error assertions.
const ErrNotDirectory = syscall.ENOTDIR

// ErrIsDirectory preserves Linux EISDIR for exact error assertions.
const ErrIsDirectory = syscall.EISDIR

// ErrNotSupported preserves Linux EOPNOTSUPP for exact error assertions.
const ErrNotSupported = syscall.EOPNOTSUPP

// ErrOverflow preserves Linux EOVERFLOW for exact error assertions.
const ErrOverflow = syscall.EOVERFLOW

// ErrOperationNotPermitted preserves Linux EPERM for exact error assertions.
const ErrOperationNotPermitted = syscall.EPERM

// ErrProtocol preserves Linux EPROTO for exact error assertions.
const ErrProtocol = syscall.EPROTO

// ErrQuotaExceeded preserves Linux EDQUOT for exhausted key quota.
const ErrQuotaExceeded = syscall.EDQUOT

// ErrRange preserves Linux ERANGE for exact error assertions.
const ErrRange = syscall.ERANGE

// ErrReadOnlyFilesystem preserves Linux EROFS for exact error assertions.
const ErrReadOnlyFilesystem = syscall.EROFS

// ErrNoProcess preserves Linux ESRCH for exact error assertions.
const ErrNoProcess = syscall.ESRCH

// ErrCrossDevice preserves Linux EXDEV for exact error assertions.
const ErrCrossDevice = syscall.EXDEV

// ErrTooManyUsers preserves Linux EUSERS for time-namespace thread restrictions.
const ErrTooManyUsers = syscall.EUSERS

// ErrNoMessage preserves Linux ENOMSG for a nonblocking System V receive.
const ErrNoMessage = syscall.ENOMSG

// ErrIdentifierRemoved preserves Linux EIDRM for woken System V IPC waiters.
const ErrIdentifierRemoved = syscall.EIDRM
