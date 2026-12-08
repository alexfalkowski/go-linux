//go:build linux

package mqueue_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/epoll"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/mqueue"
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

// Run in a private IPC namespace. An epoll wait and a receive use independent
// timeouts. The message remains queued until ReceiveTimed consumes it.
//
//	9 urgent
func ExampleQueue_Register() {
	name := queueName()
	queue, err := mqueue.New(name, mqueue.CreateOptions{
		Limits: mqueue.Limits{MaxMessages: 1, MessageSize: 32}, Permissions: 0o600,
	})
	if err != nil {
		panic(err)
	}
	defer unlinkExampleQueue(name)
	defer closeExampleQueue(queue)

	poller, err := epoll.New()
	if err != nil {
		panic(err)
	}
	defer poller.Close()
	_, err = queue.Register(poller, epoll.Readable)
	if err != nil {
		panic(err)
	}

	if err := queue.SendTimed([]byte("urgent"), 9, time.Now().Add(time.Second)); err != nil {
		panic(err)
	}
	events := make([]epoll.Event, 1)
	count, err := poller.Wait(events, time.Second)
	if err != nil {
		panic(err)
	}
	if count == 0 {
		return
	}

	buffer := make([]byte, 32)
	n, priority, err := queue.ReceiveTimed(buffer, time.Now().Add(time.Second))
	if err != nil {
		panic(err)
	}
	fmt.Printf("%d %s\n", priority, buffer[:n])
}

func TestExampleQueueRegister(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	output := test.ExampleOutput(t, ExampleQueue_Register)
	require.Equal(t, "9 urgent\n", output)
}

// Run in a private IPC namespace. An arrival wakes the observer once and
// leaves the message available to the worker.
//
//	9 urgent
func ExampleQueue_Notify() {
	name := queueName()
	queue, err := mqueue.New(name, mqueue.CreateOptions{
		Limits: mqueue.Limits{MaxMessages: 1, MessageSize: 32}, Permissions: 0o600,
	})
	if err != nil {
		panic(err)
	}
	defer unlinkExampleQueue(name)
	defer closeExampleQueue(queue)

	observer, err := queue.Notify()
	if err != nil {
		panic(err)
	}
	defer observer.Close()
	if err := observer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		panic(err)
	}
	if err := queue.SendTimed([]byte("urgent"), 9, time.Now().Add(time.Second)); err != nil {
		panic(err)
	}
	event, err := observer.Wait()
	if err != nil {
		panic(err)
	}
	if event != mqueue.MessageArrival {
		return
	}

	buffer := make([]byte, 32)
	n, priority, err := queue.ReceiveTimed(buffer, time.Now().Add(time.Second))
	if err != nil {
		panic(err)
	}
	fmt.Printf("%d %s\n", priority, buffer[:n])
}

func TestExampleQueueNotify(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	output := test.ExampleOutput(t, ExampleQueue_Notify)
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
