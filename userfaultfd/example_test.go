//go:build linux

package userfaultfd_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/mmap"
	"github.com/alexfalkowski/go-linux/v2/userfaultfd"
)

// Populate a registered page from a checkpoint before reading it in Go.
//
//	checkpoint page
func ExampleHandler_Register() {
	page := os.Getpagesize()
	region, err := mmap.Anonymous(page, mmap.Options{Protection: mmap.Read | mmap.Write})
	if err != nil {
		panic(err)
	}
	defer region.Close()

	handler, err := userfaultfd.New(0)
	if err != nil {
		panic(err)
	}
	defer handler.Close()

	registration, err := handler.Register(region, 0, page)
	if err != nil {
		panic(err)
	}

	const content = "checkpoint page"
	source := make([]byte, page)
	copy(source, content)
	if _, err := registration.Copy(0, source, 0); err != nil {
		panic(err)
	}

	fmt.Println(string(region.Bytes()[:len(content)]))
}

func TestExampleRegister(t *testing.T) {
	test.RequireUserfaultFD(t)
	test.RequireExampleOutput(t, ExampleHandler_Register, "checkpoint page")
}
