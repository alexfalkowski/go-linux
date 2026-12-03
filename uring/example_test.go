//go:build linux

package uring_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/internal/testenv"
	"github.com/alexfalkowski/go-linux/v2/uring"
)

func ExampleQueue() { //nolint:testableexamples // TestExampleQueue selects the io_uring fixture.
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

func ExampleQueue_SubmitWriteFixedAt() { //nolint:testableexamples // TestExampleFixedWrite selects the io_uring fixture.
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
