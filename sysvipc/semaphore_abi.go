//go:build linux

package sysvipc

import (
	"io/fs"
	"math"
	"os"
	"runtime"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// https://github.com/torvalds/linux/blob/v7.0/include/uapi/linux/sem.h
	semUndo                  = 0x1000
	semGetPID                = 11
	semGetValue              = 12
	semGetWaitingForIncrease = 14
	semGetWaitingForZero     = 15
	semSetValue              = 16
)

// semaphoreOperation has the native sembuf layout on both supported architectures.
type semaphoreOperation struct {
	index      uint16
	adjustment int16
	flags      int16
}

func (operation SemaphoreOperation) native() (semaphoreOperation, error) {
	unknownFlags := operation.Flags &^ (SemaphoreNowait | SemaphoreUndo)
	if operation.Index > math.MaxUint16 || unknownFlags != 0 {
		return semaphoreOperation{}, os.ErrInvalid
	}

	var flags int16
	if operation.Flags&SemaphoreNowait != 0 {
		flags |= ipcNowait
	}
	if operation.Flags&SemaphoreUndo != 0 {
		flags |= semUndo
	}
	return semaphoreOperation{index: uint16(operation.Index), adjustment: operation.Adjustment, flags: flags}, nil
}

// semaphoreDescriptor holds the largest native semid64_ds on the supported
// architectures. amd64 adds a padding word after each timestamp. arm64 uses
// the shorter asm-generic layout. x/sys supplies the shared ipc64_perm.
// https://github.com/torvalds/linux/blob/v7.0/arch/x86/include/uapi/asm/sembuf.h
// https://github.com/torvalds/linux/blob/v7.0/include/uapi/asm-generic/sembuf.h
type semaphoreDescriptor struct {
	perm          unix.SysvIpcPerm
	lastOperation int64
	fields        [6]uint64
}

func (d *semaphoreDescriptor) stat() SemaphoreStat {
	changeIndex, countIndex := 0, 1
	if runtime.GOARCH == "amd64" {
		changeIndex, countIndex = 1, 3
	}
	lastChange := int64(d.fields[changeIndex]) //nolint:gosec // Interpret the native signed timestamp bits.
	return SemaphoreStat{
		LastOperation: ipcTime(d.lastOperation),
		LastChange:    time.Unix(lastChange, 0),
		Count:         d.fields[countIndex],
		Settings:      SemaphoreSettings{OwnerUID: d.perm.Uid, OwnerGID: d.perm.Gid, Permissions: fs.FileMode(d.perm.Mode).Perm()},
		Key:           Key(d.perm.Key),
		CreatorUID:    d.perm.Cuid,
		CreatorGID:    d.perm.Cgid,
	}
}
