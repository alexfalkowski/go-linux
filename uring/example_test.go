//go:build linux

package uring_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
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
	test.RequireIOUring(t)
	test.RequireExampleOutput(t, ExampleQueue, "true 4")
}
