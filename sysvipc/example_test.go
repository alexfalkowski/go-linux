//go:build linux

package sysvipc_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/sysvipc"
	"github.com/stretchr/testify/require"
)

// A worker can address a queue by the ID from its supervisor in the same IPC
// namespace. It can receive its message type while other work stays queued.
//
//	2 rebuild index
func ExampleQueue_Receive() {
	queue, err := sysvipc.NewQueue(sysvipc.Private, 0o600)
	if err != nil {
		panic(err)
	}
	defer removeExampleQueue(queue)

	worker, err := sysvipc.QueueFromID(queue.ID())
	if err != nil {
		panic(err)
	}
	if err := queue.Send([]byte("flush log"), 1, sysvipc.Nonblocking); err != nil {
		panic(err)
	}
	if err := queue.Send([]byte("rebuild index"), 2, sysvipc.Nonblocking); err != nil {
		panic(err)
	}

	buffer := make([]byte, 32)
	count, kind, err := worker.Receive(buffer, sysvipc.ReceiveOptions{
		Select: sysvipc.MessageSelector{Mode: sysvipc.ExactType, Type: 2},
		Wait:   sysvipc.Nonblocking,
	})
	if err != nil {
		panic(err)
	}
	fmt.Printf("%d %s\n", kind, buffer[:count])
}

func TestExampleQueueReceive(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	output := test.ExampleOutput(t, ExampleQueue_Receive)
	require.Equal(t, "2 rebuild index\n", output)
}

// A worker can reserve one slot and two buffers together using the set ID
// shared by its supervisor in the same IPC namespace.
//
//	1 slot, 1 buffer remaining
func ExampleSemaphoreSet_OperateTimed() {
	set, err := sysvipc.NewSemaphoreSet(sysvipc.Private, 2, 0o600)
	if err != nil {
		panic(err)
	}
	defer removeExampleSemaphoreSet(set)
	if err := set.SetValue(0, 2); err != nil {
		panic(err)
	}
	if err := set.SetValue(1, 3); err != nil {
		panic(err)
	}

	worker, err := sysvipc.SemaphoreSetFromID(set.ID())
	if err != nil {
		panic(err)
	}
	reserved := []sysvipc.SemaphoreOperation{{Index: 0, Adjustment: -1}, {Index: 1, Adjustment: -2}}
	if err := worker.OperateTimed(reserved, time.Second); err != nil {
		panic(err)
	}
	slots, err := worker.Value(0)
	if err != nil {
		panic(err)
	}
	buffers, err := worker.Value(1)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%d slot, %d buffer remaining\n", slots, buffers)
}

func TestExampleSemaphoreSetOperateTimed(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	output := test.ExampleOutput(t, ExampleSemaphoreSet_OperateTimed)
	require.Equal(t, "1 slot, 1 buffer remaining\n", output)
	require.Empty(t, test.SystemVSemaphoreIDs(t))
}

// A supervisor publishes the segment ID and retains its own attachment. The
// worker attaches the same bytes read-only and closes its mapping independently.
//
//	ready
func ExampleSegment_Attach() {
	segment, err := sysvipc.NewSegment(sysvipc.Private, 5, 0o600)
	if err != nil {
		panic(err)
	}
	defer removeExampleSegment(segment)

	writer, err := segment.Attach(sysvipc.ReadWrite)
	if err != nil {
		panic(err)
	}
	defer closeExampleAttachment(writer)
	copy(writer.Bytes(), "ready")

	worker, err := sysvipc.SegmentFromID(segment.ID())
	if err != nil {
		panic(err)
	}
	reader, err := worker.Attach(sysvipc.ReadOnly)
	if err != nil {
		panic(err)
	}
	defer closeExampleAttachment(reader)
	fmt.Println(string(reader.Bytes()))
}

func TestExampleSegmentAttach(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	output := test.ExampleOutput(t, ExampleSegment_Attach)
	require.Equal(t, "ready\n", output)
	require.Empty(t, test.SystemVSegmentIDs(t))
}

func removeExampleQueue(queue *sysvipc.Queue) {
	if err := queue.Remove(); err != nil {
		panic(err)
	}
}

func removeExampleSemaphoreSet(set *sysvipc.SemaphoreSet) {
	if err := set.Remove(); err != nil {
		panic(err)
	}
}

func removeExampleSegment(segment *sysvipc.Segment) {
	if err := segment.Remove(); err != nil {
		panic(err)
	}
}

func closeExampleAttachment(attachment *sysvipc.Attachment) {
	if err := attachment.Close(); err != nil {
		panic(err)
	}
}
