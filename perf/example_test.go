//go:build linux

package perf_test

import (
	"fmt"
	"os"
	"runtime"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/mmap"
	"github.com/alexfalkowski/go-linux/v2/perf"
)

// Measure a worker's task time and the first write to a fresh page. The
// counts vary with the run. This prints whether both events recorded work.
//
//	both events recorded work = true
func ExampleOpenGroup() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	memory, err := mmap.Anonymous(os.Getpagesize(), mmap.Options{Protection: mmap.Write})
	if err != nil {
		panic(err)
	}
	defer memory.Close()

	flags := perf.ExcludeKernel | perf.ExcludeHypervisor
	clock := perf.Config{Event: perf.Software(perf.TaskClock), Flags: flags}
	faults := perf.Config{Event: perf.Software(perf.PageFaults), Flags: flags}
	group, err := perf.OpenGroup(perf.CurrentThread(), clock, faults)
	if err != nil {
		panic(err)
	}
	defer group.Close()

	if err := group.Enable(); err != nil {
		panic(err)
	}
	memory.Bytes()[0] = 1
	if err := group.Disable(); err != nil {
		panic(err)
	}

	reading, err := group.Read()
	if err != nil {
		panic(err)
	}
	fmt.Println("both events recorded work =", reading.Counts[0].Value > 0 && reading.Counts[1].Value > 0)
}

func TestExampleOpenGroup(t *testing.T) {
	test.RequirePerf(t)
	test.RequireExampleOutput(t, ExampleOpenGroup, "both events recorded work = true")
}
