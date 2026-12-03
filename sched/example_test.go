//go:build linux

package sched_test

import (
	"fmt"
	"runtime"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/sched"
)

func ExampleAffinity() {
	allowed, err := sched.Affinity()
	if err != nil {
		fmt.Println(err)
		return
	}

	fmt.Println(allowed.Count() > 0)
	// Output: true
}

func ExampleSetAffinity() { //nolint:testableexamples // Executed by TestSetAffinityExample in a bounded subprocess.
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread() // Keep the worker locked until it exits.

		allowed, err := sched.Affinity()
		if err != nil {
			fmt.Println(err)
			return
		}
		cpu := allowed.CPUs()[0]
		set, err := sched.NewCPUSet(cpu)
		if err != nil {
			fmt.Println(err)
			return
		}
		if err := sched.SetAffinity(set); err != nil {
			fmt.Println(err)
			return
		}

		// Run the work synchronously on this goroutine.
		effective, err := sched.Affinity()
		if err != nil {
			fmt.Println(err)
			return
		}
		fmt.Println(effective.Count() == 1 && effective.Contains(cpu))
	}()
	<-done
}

func TestSetAffinityExample(t *testing.T) {
	test.RequireExampleOutput(t, ExampleSetAffinity, "true")
}
