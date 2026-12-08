//go:build linux

package mqueue_test

import (
	"fmt"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/mqueue"
	"github.com/stretchr/testify/require"
)

// Run in a private IPC namespace. The highest-priority message arrives first.
//
//	9 urgent
func ExampleQueue_Receive() {
	name := queueName()
	queue, err := mqueue.New(name, mqueue.CreateOptions{
		Open:        mqueue.OpenOptions{Blocking: mqueue.Nonblocking},
		Limits:      mqueue.Limits{MaxMessages: 2, MessageSize: 32},
		Permissions: 0o600,
	})
	if err != nil {
		panic(err)
	}
	defer unlinkExampleQueue(name)
	defer closeExampleQueue(queue)

	if err := queue.Send([]byte("routine"), 1); err != nil {
		panic(err)
	}
	if err := queue.Send([]byte("urgent"), 9); err != nil {
		panic(err)
	}

	attributes, err := queue.Attributes()
	if err != nil {
		panic(err)
	}
	buffer := make([]byte, attributes.Limits.MessageSize)
	n, priority, err := queue.Receive(buffer)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%d %s\n", priority, buffer[:n])
}

func TestExampleQueueReceive(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	output := test.ExampleOutput(t, ExampleQueue_Receive)
	require.Equal(t, "9 urgent\n", output)
}

func unlinkExampleQueue(name string) {
	if err := mqueue.Unlink(name); err != nil {
		panic(err)
	}
}

func closeExampleQueue(queue *mqueue.Queue) {
	if err := queue.Close(); err != nil {
		panic(err)
	}
}
