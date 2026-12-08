//go:build linux

package sysvipc

import "os"

// Key identifies a System V IPC object for lookup in an IPC namespace.
type Key int32

// Private creates a new object without a key that other processes can look up.
// Processes can still share its ID, subject to the object's permissions.
const Private Key = 0

// QueueID is a kernel message queue identifier in one IPC namespace. Zero can
// identify a live queue. A negative value is invalid.
type QueueID int32

// MessageType classifies a message. A sent message's type must be positive.
type MessageType int64

// WaitMode controls whether a send or receive may block in the kernel.
type WaitMode uint8

// Blocking waits for space on send or a matching message on receive.
const Blocking WaitMode = 0

// Nonblocking returns immediately when the operation would wait.
const Nonblocking WaitMode = 1

func (mode WaitMode) flags() (uintptr, error) {
	switch mode {
	case Blocking:
		return 0, nil
	case Nonblocking:
		return ipcNowait, nil
	default:
		return 0, os.ErrInvalid
	}
}

// SelectionMode controls which queued message a receive selects.
type SelectionMode uint8

// FirstMessage selects the oldest message regardless of type.
const FirstMessage SelectionMode = 0

// ExactType selects the oldest message of the specified type.
const ExactType SelectionMode = 1

// LowestTypeAtMost selects the oldest message of the lowest queued type
// at or below the specified type.
const LowestTypeAtMost SelectionMode = 2

// ExceptType selects the oldest message whose type differs from the specified type.
const ExceptType SelectionMode = 3

// MessageSelector selects a message by type. Its zero value selects the oldest
// message.
type MessageSelector struct {
	// Type must be zero for FirstMessage and positive for the other modes.
	Type MessageType
	// Mode determines how the receive compares Type with queued message types.
	Mode SelectionMode
}

func (selector MessageSelector) native() (int64, uintptr, error) {
	if selector.Mode == FirstMessage && selector.Type == 0 {
		return 0, 0, nil
	}
	if selector.Type <= 0 {
		return 0, 0, os.ErrInvalid
	}

	messageType := int64(selector.Type)
	switch selector.Mode {
	case ExactType:
		return messageType, 0, nil
	case LowestTypeAtMost:
		return -messageType, 0, nil
	case ExceptType:
		return messageType, msgExcept, nil
	default:
		return 0, 0, os.ErrInvalid
	}
}

// TruncationMode controls what happens when a selected message exceeds the buffer.
type TruncationMode uint8

// PreserveMessage leaves an oversized message queued and returns E2BIG.
const PreserveMessage TruncationMode = 0

// TruncateMessage consumes an oversized message, discarding the bytes that
// do not fit in the buffer.
const TruncateMessage TruncationMode = 1

func (mode TruncationMode) flags() (uintptr, error) {
	switch mode {
	case PreserveMessage:
		return 0, nil
	case TruncateMessage:
		return msgNoError, nil
	default:
		return 0, os.ErrInvalid
	}
}

// ReceiveOptions controls selection, waiting, and truncation. The zero value
// blocks for the first message and requires room for its entire payload.
type ReceiveOptions struct {
	// Select chooses a queued message. The default selects the oldest.
	Select MessageSelector
	// Wait controls whether to block until a matching message arrives.
	Wait WaitMode
	// Truncation controls whether an oversized message stays queued or is consumed.
	Truncation TruncationMode
}
