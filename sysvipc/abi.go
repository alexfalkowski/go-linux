//go:build linux

package sysvipc

import (
	"io/fs"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	// https://github.com/torvalds/linux/blob/v7.0/include/uapi/linux/ipc.h
	ipcRemove    = 0
	ipcSet       = 1
	ipcStat      = 2
	ipcCreate    = 0o1000
	ipcExclusive = 0o2000
	ipcNowait    = 0o4000

	// https://github.com/torvalds/linux/blob/v7.0/include/uapi/linux/msg.h
	msgNoError = 0o10000
	msgExcept  = 0o20000

	messageHeader  = 8
	messagePadding = 2*messageHeader - 1
)

// queueDescriptor is the native msqid64_ds on Linux amd64 and arm64. Both
// architectures use the asm-generic layout with 64-bit long fields and direct
// msgctl commands. x/sys supplies the nested ipc64_perm.
// https://github.com/torvalds/linux/blob/v7.0/include/uapi/asm-generic/msgbuf.h
type queueDescriptor struct {
	// Perm carries the IPC key, ownership IDs, permissions and sequence number.
	Perm unix.SysvIpcPerm
	// LastSend is the last send time in Unix seconds, or zero before the first send.
	LastSend int64
	// LastReceive is the last receive time in Unix seconds, or zero before the first receive.
	LastReceive int64
	// LastChange is the creation or last settings change time in Unix seconds.
	LastChange int64
	// Bytes counts only the payload bytes currently queued.
	Bytes uint64
	// Messages counts all queued messages, including those with empty payloads.
	Messages uint64
	// MaxBytes holds the native unsigned long queue capacity.
	MaxBytes uint64
	// LastSendPID is the last sender's PID in the caller's PID namespace.
	LastSendPID int32
	// LastReceivePID is the last receiver's PID in the caller's PID namespace.
	LastReceivePID int32
	_              [2]uint64
}

func (d *queueDescriptor) stat() QueueStat {
	return QueueStat{
		Key:            Key(d.Perm.Key),
		CreatorUID:     d.Perm.Cuid,
		CreatorGID:     d.Perm.Cgid,
		Settings:       QueueSettings{MaxBytes: d.MaxBytes, OwnerUID: d.Perm.Uid, OwnerGID: d.Perm.Gid, Permissions: fs.FileMode(d.Perm.Mode).Perm()},
		Bytes:          d.Bytes,
		Messages:       d.Messages,
		LastSend:       messageTime(d.LastSend),
		LastReceive:    messageTime(d.LastReceive),
		LastChange:     time.Unix(d.LastChange, 0),
		LastSendPID:    d.LastSendPID,
		LastReceivePID: d.LastReceivePID,
	}
}

func messageTime(seconds int64) time.Time {
	if seconds == 0 {
		return time.Time{}
	}
	return time.Unix(seconds, 0)
}

// messageBuffer aligns the native long header and puts the payload immediately
// after it. The syscall size always excludes the header and allocation padding.
func messageBuffer(size int) ([]int64, []byte) {
	words := make([]int64, (size+messagePadding)/messageHeader)
	record := unsafe.Slice((*byte)(unsafe.Pointer(&words[0])), messageHeader+size)
	return words, record[messageHeader:]
}
