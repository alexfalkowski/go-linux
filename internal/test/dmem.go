//go:build linux

package test

import (
	"bufio"
	"io"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/testenv"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// RequireDmemFixture selects and validates the disposable guest test provider.
func RequireDmemFixture(t *testing.T) {
	t.Helper()
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != "cgroup" || options.DmemCoverage != testenv.IncludeDmemFixture {
		t.Skip("device-memory charging requires the cgroup profile and dmem-fixture=true")
	}
	_, err = testenv.CheckDmemFixture()
	require.NoError(t, err)
}

// DmemWorkloadChild charges its cgroup after migration and retains one charge
// until the parent closes its input. Child assertions check the provider ABI.
func DmemWorkloadChild(t *testing.T) {
	t.Helper()
	if os.Args[len(os.Args)-1] != "dmem-workload" {
		return
	}

	input := bufio.NewReader(os.Stdin)
	_, err := os.Stdout.Write([]byte{1})
	require.NoError(t, err)
	_, err = input.ReadByte()
	require.NoError(t, err, "parent must migrate the workload before allocation")

	first, err := os.Open(testenv.DmemFixtureDevice)
	require.NoError(t, err, "first charge must fit the ancestor limit")
	Cleanup(t, first)
	second, err := os.Open(testenv.DmemFixtureDevice)
	if second != nil {
		Cleanup(t, second)
	}
	require.ErrorIs(t, err, unix.EAGAIN, "second charge must reach the ancestor limit")

	_, err = os.Stdout.Write([]byte{2})
	require.NoError(t, err)
	_, err = input.ReadByte()
	require.ErrorIs(t, err, io.EOF, "parent closes input to release the first charge")
}
