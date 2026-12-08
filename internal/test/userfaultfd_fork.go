//go:build linux && cgo

package test

import (
	"io"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test/faultaccess"
	"github.com/stretchr/testify/require"
)

// StartForkFaultRead forks a child that reads a byte from the inherited
// mapping. The parent must consume the fork notification before the load.
func StartForkFaultRead(t *testing.T, address *byte) *ForkFaultReader {
	t.Helper()
	descriptors := FaultDescriptors(t)
	require.Len(t, descriptors, 1)
	var inherited int
	for fd := range descriptors {
		inherited = fd
	}

	reader, writer := Pipe(t)
	output := int(writer.Fd())
	fork := StartRead(t, func() (int, error) {
		return faultaccess.ForkReadByte(address, inherited, output)
	})
	fixture := &ForkFaultReader{fork: fork, reader: reader}
	t.Cleanup(func() {
		if fixture.reaped {
			return
		}
		if fixture.process == nil {
			select {
			case result := <-fork:
				if result.Err != nil {
					return
				}

				process, err := os.FindProcess(result.Value)
				require.NoError(t, err)
				fixture.process = process
			default:
				// The bounded test process may still be inside fork.
				// The native child also has its own alarm after fork.
				return
			}
		}
		_ = fixture.process.Kill()
		_, _ = fixture.process.Wait()
	})
	return fixture
}

// ForkFaultReader owns the result pipe and reaping for a native fork fixture.
type ForkFaultReader struct {
	fork    <-chan ReadResult[int]
	reader  *os.File
	process *os.Process
	reaped  bool
}

// Read returns the child's observed byte and reaps the child.
func (r *ForkFaultReader) Read(t *testing.T) byte {
	t.Helper()
	result := Receive(t, r.fork)
	require.NoError(t, result.Err)
	process, err := os.FindProcess(result.Value)
	require.NoError(t, err)
	r.process = process

	var data [1]byte
	_, err = io.ReadFull(r.reader, data[:])
	require.NoError(t, err)
	state, err := process.Wait()
	require.NoError(t, err)
	r.reaped = true
	require.True(t, state.Success(), "native fork reader: %s", state)
	return data[0]
}
