//go:build linux

package sysvipc_test

import (
	"fmt"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/sysvipc"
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

func removeExampleQueue(queue *sysvipc.Queue) {
	if err := queue.Remove(); err != nil {
		panic(err)
	}
}
