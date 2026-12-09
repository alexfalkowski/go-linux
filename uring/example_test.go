//go:build linux

package uring_test

import (
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/eventfd"
	"github.com/alexfalkowski/go-linux/v7/file"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/alexfalkowski/go-linux/v7/uring"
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

// The worker reads two pages and uses request IDs to find the bytes for each page.
//
//	page data
func ExampleQueue_SubmitBatch() {
	file, err := os.CreateTemp("", "pages")
	if err != nil {
		panic(err)
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err := file.WriteString("pagedata"); err != nil {
		panic(err)
	}

	queue, err := uring.New(2)
	if err != nil {
		panic(err)
	}
	defer queue.Close()

	first, second := make([]byte, 4), make([]byte, 4)
	ids, submitErr := queue.SubmitBatch(uring.ReadAt(file, first, 0), uring.ReadAt(file, second, 4))
	results := make(map[uring.RequestID]int, len(ids))
	for range ids {
		result, err := queue.WaitTimeout(time.Second)
		if err != nil {
			panic(err)
		}
		if result.Err != nil {
			panic(result.Err)
		}
		results[result.ID] = result.N
	}
	if submitErr != nil {
		panic(submitErr)
	}

	fmt.Println(string(first[:results[ids[0]]]), string(second[:results[ids[1]]]))
}

func TestExampleQueueSubmitBatch(t *testing.T) {
	test.RequireIOUring(t, testenv.OrdinaryIO)
	test.RequireExampleOutput(t, ExampleQueue_SubmitBatch, "page data")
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

// The worker reserves a new journal segment, writes its first record, and syncs it.
//
//	reserved a segment, wrote 13 bytes and synced
func ExampleQueue_SubmitLinked() {
	segment, err := os.CreateTemp("", "journal")
	if err != nil {
		panic(err)
	}
	defer os.Remove(segment.Name())
	defer segment.Close()

	queue, err := uring.New(3)
	if err != nil {
		panic(err)
	}
	defer queue.Close()

	record := [][]byte{[]byte("header"), []byte("payload")}
	ids, submitErr := queue.SubmitLinked(
		uring.Fallocate(segment, file.KeepSize, 0, 64*1024),
		uring.WritevAt(segment, record, 0),
		uring.Sync(segment, uring.SyncData),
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
	reserved, write, flushed := results[ids[0]], results[ids[1]], results[ids[2]]
	if reserved.Err != nil {
		panic(reserved.Err)
	}
	if write.Err != nil {
		panic(write.Err)
	}
	if write.N != len(record[0])+len(record[1]) {
		panic("short journal write")
	}
	if flushed.Err != nil {
		panic(flushed.Err)
	}

	fmt.Printf("reserved a segment, wrote %d bytes and synced\n", write.N)
}

func TestExampleLinkedJournalSegment(t *testing.T) {
	test.RequireIOUring(t, testenv.OrdinaryIO)
	test.RequireExampleOutput(t, ExampleQueue_SubmitLinked, "reserved a segment, wrote 13 bytes and synced")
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

// The worker writes the header and payload from one registered buffer.
//
//	13 bytes: headerpayload
func ExampleQueue_SubmitWritevFixedAt() {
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

	buffer := []byte("header...payload")
	if err := queue.RegisterFiles([]*os.File{file}); err != nil {
		panic(err)
	}
	if err := queue.RegisterBuffers([][]byte{buffer}); err != nil {
		panic(err)
	}
	if _, err := queue.SubmitWritevFixedAt(0, 0, [][]byte{buffer[:6], buffer[9:]}, 0); err != nil {
		panic(err)
	}
	result, err := queue.WaitTimeout(time.Second)
	if err != nil {
		panic(err)
	}
	if result.Err != nil {
		panic(result.Err)
	}
	content, err := os.ReadFile(file.Name())
	if err != nil {
		panic(err)
	}

	fmt.Printf("%d bytes: %s\n", result.N, content)
}

func TestExampleFixedVectorWrite(t *testing.T) {
	test.RequireIOUring(t, testenv.IncludeFixedVectorIO)
	test.RequireExampleOutput(t, ExampleQueue_SubmitWritevFixedAt, "13 bytes: headerpayload")
}

// The worker waits for pipe readiness, then reads the message itself.
//
//	matched=true readable=true message=ready
func ExampleQueue_SubmitPoll() {
	queue, err := uring.New(1)
	if err != nil {
		panic(err)
	}
	defer queue.Close()

	reader, writer, err := os.Pipe()
	if err != nil {
		panic(err)
	}
	defer reader.Close()
	defer writer.Close()

	id, err := queue.SubmitPoll(reader, uring.Readable)
	if err != nil {
		panic(err)
	}
	if _, err := writer.WriteString("ready"); err != nil {
		panic(err)
	}
	result, err := queue.WaitTimeout(time.Second)
	if err != nil {
		panic(err)
	}
	if result.Err != nil {
		panic(result.Err)
	}
	if err := reader.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		panic(err)
	}
	var message [5]byte
	if _, err := io.ReadFull(reader, message[:]); err != nil {
		panic(err)
	}
	fmt.Printf("matched=%t readable=%t message=%s\n", result.ID == id, result.PollEvents()&uring.Readable != 0, message[:])
}

func TestExamplePoll(t *testing.T) {
	test.RequireIOUring(t, testenv.OrdinaryIO)
	test.RequireExampleOutput(t, ExampleQueue_SubmitPoll, "matched=true readable=true message=ready")
}

// An eventfd signal prompts the worker to collect a write completion.
//
//	matched=true wrote 4 bytes
func ExampleQueue_RegisterEventFD() {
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
	counter, err := eventfd.New(0, eventfd.Default)
	if err != nil {
		panic(err)
	}
	defer counter.Close()

	if err := queue.RegisterEventFD(counter); err != nil {
		panic(err)
	}
	id, err := queue.SubmitWriteAt(file, []byte("page"), 0)
	if err != nil {
		panic(err)
	}
	if err := counter.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		panic(err)
	}
	if _, err := counter.ReadValue(); err != nil {
		panic(err)
	}
	result, err := queue.WaitTimeout(0)
	if err != nil {
		panic(err)
	}
	if result.Err != nil {
		panic(result.Err)
	}
	fmt.Printf("matched=%t wrote %d bytes\n", result.ID == id, result.N)
}

func TestExampleRegisterEventFD(t *testing.T) {
	test.RequireIOUring(t, testenv.EventFDIO)
	test.RequireExampleOutput(t, ExampleQueue_RegisterEventFD, "matched=true wrote 4 bytes")
}
