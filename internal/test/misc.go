//go:build linux

package test

import (
	"bufio"
	"errors"
	"io"
	"os"
	"testing"
	"unsafe"

	"github.com/alexfalkowski/go-linux/v7/cgroup"
	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// RequireMiscSEV selects the hardware-backed case and verifies capacity on the
// visible hierarchy root. An unselected fixture is skipped.
func RequireMiscSEV(t *testing.T) {
	t.Helper()
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != "cgroup" || options.MiscCoverage != testenv.IncludeSEVAccounting {
		t.Skip("SEV accounting requires the cgroup profile and misc-sev=true")
	}

	root, err := cgroup.Open("/sys/fs/cgroup")
	require.NoError(t, err)
	Cleanup(t, root)
	capacity, err := root.MiscCapacity()
	require.NoError(t, err)
	require.GreaterOrEqual(t, capacity[cgroup.MiscSEV], uint64(2))
}

// MiscSEVWorkload holds one SEV ASID after proving that the ancestor limit
// refuses a second allocation. The parent releases the ASID by closing input.
func MiscSEVWorkload(t *testing.T) {
	t.Helper()
	if os.Args[len(os.Args)-1] != "misc-sev-workload" {
		return
	}

	input := bufio.NewReader(os.Stdin)
	_, err := os.Stdout.Write([]byte{1})
	require.NoError(t, err)
	_, err = input.ReadByte()
	require.NoError(t, err, "parent must migrate the workload before allocation")

	device, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	require.NoError(t, err)
	Cleanup(t, device)

	require.NoError(t, createSEVVM(t, int(device.Fd())), "first SEV initialization must acquire an ASID")
	err = createSEVVM(t, int(device.Fd()))
	require.ErrorIs(t, err, unix.EBUSY, "the misc controller must refuse the second ASID")

	_, err = os.Stdout.Write([]byte{2})
	require.NoError(t, err)
	_, err = input.ReadByte()
	require.ErrorIs(t, err, io.EOF)
}

func createSEVVM(t *testing.T, device int) error {
	t.Helper()

	// amd64 KVM_CREATE_VM and KVM_MEMORY_ENCRYPT_OP from linux/kvm.h.
	const createVM = 0xae01
	const memoryEncryptOp = 0xc008aeba
	fd, err := unix.IoctlRetInt(device, createVM)
	if err != nil {
		return err
	}

	// The amd64 UAPI kvm_sev_cmd uses command ID 0 for KVM_SEV_INIT.
	// Initialization charges an ASID without creating a vCPU or running a VM.
	command := struct {
		id       uint32
		padding  uint32
		data     uint64
		firmware uint32
		sevFD    uint32
	}{}
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), memoryEncryptOp, uintptr(unsafe.Pointer(&command)))
	if errno != 0 {
		return errors.Join(errno, unix.Close(fd))
	}

	t.Cleanup(func() {
		require.NoError(t, unix.Close(fd))
	})
	return nil
}
