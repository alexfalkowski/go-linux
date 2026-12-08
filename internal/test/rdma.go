//go:build linux

package test

import (
	"bufio"
	"encoding/binary"
	"io"
	"os"
	"runtime"
	"strconv"
	"testing"
	"unsafe"

	"github.com/alexfalkowski/go-linux/v7/capability"
	"github.com/alexfalkowski/go-linux/v7/cgroup"
	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// CgroupRDMAFixture pins the selected Soft-RoCE device until test cleanup.
// Its name selects cgroup limits. Its O_PATH file can be inherited by a workload.
func CgroupRDMAFixture(t *testing.T) (cgroup.RDMADevice, *os.File) {
	t.Helper()
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != "cgroup" || options.CgroupRDMADevice == "" {
		t.Skip("RDMA accounting requires the cgroup profile and rdma-device fixture")
	}
	file, name, err := testenv.OpenRDMADevice(options.CgroupRDMADevice)
	require.NoError(t, err)
	Cleanup(t, file)
	return name, file
}

// MakeCgroupControlReadOnly removes write permission on a test-owned control
// file and drops the test thread's ability to override its mode bits. The
// calling test goroutine stays locked until it exits and retires the thread.
func MakeCgroupControlReadOnly(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, os.Chmod(path, 0o444))
	LockThread()
	sets, err := capability.Current()
	require.NoError(t, err)
	sets.Effective &^= capability.DACOverride
	require.NoError(t, capability.SetCurrent(sets))
}

// RDMAWorkloadChild waits for cgroup migration, charges one handle and object,
// and checks that another allocation of the selected resource is refused. It
// holds the successful allocations until its parent closes the input pipe.
func RDMAWorkloadChild(t *testing.T) {
	t.Helper()
	resource := cgroup.RDMAResource(os.Args[len(os.Args)-1])
	if resource != cgroup.HCAHandle && resource != cgroup.HCAObject {
		return
	}

	input := bufio.NewReader(os.Stdin)
	_, err := os.Stdout.Write([]byte{1})
	require.NoError(t, err)
	_, err = input.ReadByte()
	require.NoError(t, err, "parent must migrate the workload before allocation")

	device := openRDMAFixture(t)
	require.NoError(t, rdmaContext(device), "first userspace context must fit the limit")
	require.NoError(t, rdmaProtectionDomain(device), "first protection domain must fit the limit")

	var refused error
	if resource == cgroup.HCAHandle {
		second := openRDMAFixture(t)
		refused = rdmaContext(second)
	} else {
		refused = rdmaProtectionDomain(device)
	}
	require.ErrorIs(t, refused, unix.EAGAIN, "the RDMA controller must refuse the second allocation")
	_, err = os.Stdout.Write([]byte{2})
	require.NoError(t, err)
	_, err = input.ReadByte()
	require.ErrorIs(t, err, io.EOF, "parent closes the input to release the resources")
}

func openRDMAFixture(t *testing.T) int {
	t.Helper()
	// Each context needs an independent open of the parent's validated node.
	path := "/proc/self/fd/" + strconv.Itoa(FileChildNumber)
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_CLOEXEC, 0)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, unix.Close(fd))
	})
	return fd
}

func rdmaContext(fd int) error {
	const getContext = 0
	var response [2]uint32
	if err := writeRDMACommand(fd, getContext, 2, &response[0]); err != nil {
		return err
	}

	return unix.Close(int(response[0])) // GET_CONTEXT also opens an async event descriptor.
}

func rdmaProtectionDomain(fd int) error {
	const allocPD = 3
	var response uint32
	return writeRDMACommand(fd, allocPD, 1, &response)
}

func writeRDMACommand(fd int, operation uint32, responseWords uint16, response *uint32) error {
	// ib_uverbs_cmd_hdr followed by the aligned response pointer shared by
	// GET_CONTEXT and ALLOC_PD. Soft-RoCE needs no provider-specific payload.
	// https://github.com/torvalds/linux/blob/v7.0/include/uapi/rdma/ib_user_verbs.h
	var (
		command [16]byte
		pin     runtime.Pinner
	)
	pin.Pin(response)
	defer pin.Unpin()
	order := binary.NativeEndian
	order.PutUint32(command[:4], operation)
	order.PutUint16(command[4:6], uint16(len(command)/4))
	order.PutUint16(command[6:8], responseWords)
	order.PutUint64(command[8:16], uint64(uintptr(unsafe.Pointer(response))))

	n, err := unix.Write(fd, command[:])
	if err != nil {
		return err
	}
	if n != len(command) {
		return io.ErrShortWrite
	}
	return nil
}
