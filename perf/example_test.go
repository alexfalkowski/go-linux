//go:build linux

package perf_test

import (
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/mmap"
	"github.com/alexfalkowski/go-linux/v7/perf"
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

// Sample the first writes to a worker's anonymous pages. The returned sample
// identifies the worker and gives a Linux monotonic timestamp.
//
//	got a fault sample = true
func ExampleOpenSampler() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	memory, err := mmap.Anonymous(os.Getpagesize(), mmap.Options{Protection: mmap.Write})
	if err != nil {
		panic(err)
	}
	defer memory.Close()

	sampler, err := perf.OpenSampler(perf.CurrentThread(), perf.SamplingConfig{
		Event: perf.Config{
			Event: perf.Software(perf.MinorPageFaults),
			Flags: perf.ExcludeKernel | perf.ExcludeHypervisor,
		},
		Period:    1,
		Fields:    perf.SampleTID | perf.SampleTime,
		RingPages: 1,
	})
	if err != nil {
		panic(err)
	}
	defer sampler.Close()

	if err := sampler.Enable(); err != nil {
		panic(err)
	}
	memory.Bytes()[0] = 1
	if err := sampler.Disable(); err != nil {
		panic(err)
	}

	if err := sampler.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		panic(err)
	}
	record, err := sampler.ReadRecord()
	if err != nil {
		panic(err)
	}
	fmt.Println("got a fault sample =", record.Header.Type == perf.RecordSample && record.Sample.TID > 0 && record.Sample.Time > 0)
}

func TestExampleOpenSampler(t *testing.T) {
	test.RequirePerf(t)
	test.RequireExampleOutput(t, ExampleOpenSampler, "got a fault sample = true")
}
