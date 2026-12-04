//go:build linux

package uring_test

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/internal/testenv"
	"github.com/alexfalkowski/go-linux/v2/uring"
)

// The completion identifies the submitted page write and reports its byte count.
//
//	true 4
func ExampleQueue() {
	file, err := os.CreateTemp("", "pages")
	if err != nil {
		panic(err)
	}
	defer os.Remove(file.Name())
	defer file.Close()

	queue, err := uring.New(2)
	if err != nil {
		panic(err)
	}
	defer queue.Close()

	id, err := queue.SubmitWriteAt(file, []byte("page"), 0)
	if err != nil {
		panic(err)
	}
	result, err := queue.Wait()
	if err != nil {
		panic(err)
	}
	if result.Err != nil {
		panic(result.Err)
	}

	fmt.Println(result.ID == id, result.N)
}

func TestExampleQueue(t *testing.T) {
	test.RequireIOUring(t, testenv.OrdinaryIO)
	test.RequireExampleOutput(t, ExampleQueue, "true 4")
}

// After the journal write and data sync complete, the worker prints their results.
//
//	written=true bytes=13 synced=true
func ExampleQueue_SubmitSync() {
	file, err := os.CreateTemp("", "journal")
	if err != nil {
		panic(err)
	}
	defer os.Remove(file.Name())
	defer file.Close()

	queue, err := uring.New(1)
	if err != nil {
		panic(err)
	}
	defer queue.Close()

	record := [][]byte{[]byte("header"), []byte("payload")}
	writeID, err := queue.SubmitWritevAt(file, record, 0)
	if err != nil {
		panic(err)
	}
	write, err := queue.Wait()
	if err != nil {
		panic(err)
	}
	if write.Err != nil {
		panic(write.Err)
	}
	if write.N != len(record[0])+len(record[1]) {
		panic("short journal write")
	}

	syncID, err := queue.SubmitSync(file, uring.SyncData)
	if err != nil {
		panic(err)
	}
	flushed, err := queue.Wait()
	if err != nil {
		panic(err)
	}
	if flushed.Err != nil {
		panic(flushed.Err)
	}

	fmt.Printf("written=%t bytes=%d synced=%t\n", write.ID == writeID, write.N, flushed.ID == syncID)
}

func TestExampleVectoredWriteAndSync(t *testing.T) {
	test.RequireIOUring(t, testenv.OrdinaryIO)
	test.RequireExampleOutput(t, ExampleQueue_SubmitSync, "written=true bytes=13 synced=true")
}

// The journal record is durable after its write and linked data sync complete.
//
//	wrote 13 bytes and synced
func ExampleQueue_SubmitLinked() {
	file, err := os.CreateTemp("", "journal")
	if err != nil {
		panic(err)
	}
	defer os.Remove(file.Name())
	defer file.Close()

	queue, err := uring.New(2)
	if err != nil {
		panic(err)
	}
	defer queue.Close()

	record := [][]byte{[]byte("header"), []byte("payload")}
	ids, submitErr := queue.SubmitLinked(
		uring.WritevAt(file, record, 0),
		uring.Sync(file, uring.SyncData),
	)
	results := make(map[uring.RequestID]uring.Completion)
	for range ids {
		result, err := queue.WaitTimeout(time.Second)
		if err != nil {
			panic(err)
		}
		results[result.ID] = result
	}
	if submitErr != nil {
		panic(submitErr)
	}
	write, flushed := results[ids[0]], results[ids[1]]
	if write.Err != nil {
		panic(write.Err)
	}
	if write.N != len(record[0])+len(record[1]) {
		panic("short journal write")
	}
	if flushed.Err != nil {
		panic(flushed.Err)
	}

	fmt.Printf("wrote %d bytes and synced\n", write.N)
}

func TestExampleLinkedWriteAndSync(t *testing.T) {
	test.RequireIOUring(t, testenv.OrdinaryIO)
	test.RequireExampleOutput(t, ExampleQueue_SubmitLinked, "wrote 13 bytes and synced")
}

// Both IDs receive a completion, even when the read finishes before cancellation.
//
//	read=true cancel=true
func ExampleQueue_SubmitCancel() {
	file, err := os.CreateTemp("", "pages")
	if err != nil {
		panic(err)
	}
	defer os.Remove(file.Name())
	defer file.Close()

	queue, err := uring.New(1)
	if err != nil {
		panic(err)
	}
	defer queue.Close()

	buffer := make([]byte, 4096)
	readID, err := queue.SubmitReadAt(file, buffer, 0)
	if err != nil {
		panic(err)
	}
	cancelID, err := queue.SubmitCancel(readID)
	if err != nil {
		panic(err)
	}

	completions := make(map[uring.RequestID]uring.Completion)
	for range 2 {
		completion, err := queue.Wait()
		if err != nil {
			panic(err)
		}
		completions[completion.ID] = completion
	}
	// Each completion has its own outcome. The buffer can now be reused.
	_, readCompleted := completions[readID]
	_, cancelCompleted := completions[cancelID]
	fmt.Printf("read=%t cancel=%t\n", readCompleted, cancelCompleted)
}

func TestExampleCancel(t *testing.T) {
	test.RequireIOUring(t, testenv.CancellationIO)
	test.RequireExampleOutput(t, ExampleQueue_SubmitCancel, "read=true cancel=true")
}

// The completion identifies the fixed write and reports its byte count.
//
//	true 4
func ExampleQueue_SubmitWriteFixedAt() {
	file, err := os.CreateTemp("", "pages")
	if err != nil {
		panic(err)
	}
	defer os.Remove(file.Name())
	defer file.Close()

	queue, err := uring.New(2)
	if err != nil {
		panic(err)
	}
	defer queue.Close()

	page := make([]byte, 4096)
	if err := queue.RegisterFiles([]*os.File{file}); err != nil {
		panic(err)
	}
	if err := queue.RegisterBuffers([][]byte{page}); err != nil {
		panic(err)
	}

	length := copy(page, "page")
	id, err := queue.SubmitWriteFixedAt(0, 0, length, 0)
	if err != nil {
		panic(err)
	}
	result, err := queue.Wait()
	if err != nil {
		panic(err)
	}
	if result.Err != nil {
		panic(result.Err)
	}

	fmt.Println(result.ID == id, result.N)
}

func TestExampleFixedWrite(t *testing.T) {
	test.RequireIOUring(t, testenv.IncludeFixedIO)
	test.RequireExampleOutput(t, ExampleQueue_SubmitWriteFixedAt, "true 4")
}
