//go:build linux

package userfaultfd_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/memfd"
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
	test.RequireUserfaultFD(t, 0)
	test.RequireExampleOutput(t, ExampleHandler_Register, "checkpoint page")
}

// Resume reads from a cached shared page before giving the mapping to Go workers.
//
//	checkpoint page
func ExampleRegistration_Continue() {
	page := os.Getpagesize()
	file, err := memfd.New("checkpoint", memfd.Options{})
	if err != nil {
		panic(err)
	}
	defer file.Close()
	if err := file.Truncate(int64(page)); err != nil {
		panic(err)
	}
	const content = "checkpoint page"
	if _, err := file.WriteAt([]byte(content), 0); err != nil {
		panic(err)
	}
	region, err := file.Map(0, page, mmap.Options{Mode: mmap.Shared, Protection: mmap.Read | mmap.Write})
	if err != nil {
		panic(err)
	}
	defer region.Close()

	handler, err := userfaultfd.New(userfaultfd.MinorShmem)
	if err != nil {
		panic(err)
	}
	defer handler.Close()
	registration, err := handler.RegisterWithModes(region, 0, page, userfaultfd.Minor)
	if err != nil {
		panic(err)
	}
	if _, err := registration.Continue(0, page, 0); err != nil {
		panic(err)
	}
	if err := registration.Unregister(); err != nil {
		panic(err)
	}

	fmt.Println(string(region.Bytes()[:len(content)]))
}

func TestExampleContinue(t *testing.T) {
	test.RequireUserfaultFD(t, userfaultfd.MinorShmem)
	test.RequireExampleOutput(t, ExampleRegistration_Continue, "checkpoint page")
}
