//go:build linux

package process_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/process"
	"github.com/stretchr/testify/require"
)

func ExampleWait() { //nolint:testableexamples // Executed in a dedicated subprocess by TestWaitExample.
	// Run this in a dedicated supervisor that owns wait status for its children.
	if err := process.EnableChildSubreaper(); err != nil {
		panic(err)
	}

	child, err := os.StartProcess("/bin/sh", []string{"sh", "-c", "exit 23"}, &os.ProcAttr{})
	if err != nil {
		panic(err)
	}
	defer func() { _ = child.Release() }()

	exit, err := process.Wait()
	if err != nil {
		panic(err)
	}

	fmt.Println(exit.Code) // 23
}

func TestWaitExample(t *testing.T) {
	const marker = "wait-example"
	if os.Args[len(os.Args)-1] == marker {
		ExampleWait()
		return
	}

	ctx, command := test.Command(t, t.Name(), "--", marker)
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err())
	require.NoError(t, err, "%s", output)
	require.Contains(t, string(output), "23\n")
}
