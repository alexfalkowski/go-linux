//go:build linux

package test

import (
	"encoding/binary"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/netlink"
	"github.com/alexfalkowski/go-linux/v7/sched"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

const taskstatsWorker = "taskstats-worker"

// InInitialNetworkNamespace independently checks the procfs namespace inode.
func InInitialNetworkNamespace(t *testing.T) bool {
	t.Helper()
	const initialInode = 0xeffffff9 // NET_NS_INIT_INO from the Linux nsfs UAPI.
	var stat unix.Stat_t
	require.NoError(t, unix.Stat("/proc/thread-self/ns/net", &stat))
	return stat.Ino == initialInode
}

// RunTaskstatsWorker handles the self-exec marker. In the child, it pins the
// caller before exec so the single-threaded workload retains that CPU and PID.
func RunTaskstatsWorker(t *testing.T) {
	t.Helper()
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != taskstatsWorker {
		return
	}

	cpu, err := strconv.Atoi(os.Args[len(os.Args)-1])
	require.NoError(t, err)
	cpus, err := sched.NewCPUSet(cpu)
	require.NoError(t, err)

	thread := LockThread()
	require.NoError(t, sched.SetAffinity(cpus))
	require.Equal(t, []int{cpu}, ThreadAffinity(t, thread))

	// The shell uses only builtins and burns CPU without spawning descendants.
	const work = "i=0; while [ \"$i\" -lt 200000 ]; do i=$((i + 1)); done"
	require.NoError(t, unix.Exec("/bin/sh", []string{"sh", "-c", work}, nil))
}

// StartTaskstatsWorker starts the bounded CPU fixture. The caller can drain exit
// records as the child runs and must Wait before asserting its final accounting.
func StartTaskstatsWorker(t *testing.T, cpu int) *exec.Cmd {
	t.Helper()
	_, command := Command(t, t.Name(), "--", taskstatsWorker, strconv.Itoa(cpu))
	command.Stderr = os.Stderr
	CleanupCommand(t, command)
	require.NoError(t, command.Start())
	return command
}

// ExitOnCPU runs and reaps a small child on the selected CPU.
func ExitOnCPU(t *testing.T, cpus sched.CPUSet) {
	t.Helper()
	LockedThread(t, func() {
		require.NoError(t, sched.SetAffinity(cpus))
		command := exec.CommandContext(t.Context(), "/bin/true")
		require.NoError(t, command.Run())
	})
}

// NotifyNetlinkInput observes delivery to a fixture socket even if its Go reader
// drains the datagram immediately. Keep the descriptor owned through cleanup.
func NotifyNetlinkInput(t *testing.T, fd int) <-chan os.Signal {
	t.Helper()
	input := make(chan os.Signal, 1)
	signal.Notify(input, unix.SIGIO)
	t.Cleanup(func() { signal.Stop(input) })
	_, err := unix.FcntlInt(uintptr(fd), unix.F_SETOWN, os.Getpid())
	require.NoError(t, err)
	flags := Fcntl(t, fd, unix.F_GETFL)
	_, err = unix.FcntlInt(uintptr(fd), unix.F_SETFL, flags|unix.O_ASYNC)
	require.NoError(t, err)
	return input
}

// RemoveSocketFilter restores delivery of acknowledgements on the test-owned socket.
func RemoveSocketFilter(t *testing.T, fd int) {
	t.Helper()
	require.NoError(t, unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_DETACH_FILTER, 0))
}

// NetlinkInputPending checks whether the still-owned socket has a queued datagram.
func NetlinkInputPending(t *testing.T, fd int) bool {
	t.Helper()
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}} //nolint:gosec // Linux file descriptor.
	for {
		n, err := unix.Poll(fds, 0)
		if err == unix.EINTR {
			continue
		}
		require.NoError(t, err)
		return n > 0
	}
}

// TaskstatsTask builds a native aggregate PID attribute with basic CPU counters.
func TaskstatsTask(t *testing.T, id uint32, user, system uint64) netlink.Attribute {
	t.Helper()
	return taskstatsAggregate(t, unix.TASKSTATS_TYPE_AGGR_PID, unix.TASKSTATS_TYPE_PID, id, user, system)
}

// TaskstatsThreadGroup builds a native aggregate TGID attribute with basic CPU counters.
func TaskstatsThreadGroup(t *testing.T, id uint32, user, system uint64) netlink.Attribute {
	t.Helper()
	return taskstatsAggregate(t, unix.TASKSTATS_TYPE_AGGR_TGID, unix.TASKSTATS_TYPE_TGID, id, user, system)
}

func taskstatsAggregate(t *testing.T, aggregate, identity netlink.AttributeType, id uint32, user, system uint64) netlink.Attribute {
	t.Helper()
	// Use the Linux taskstats ABI, including the legacy unflagged outer nest,
	// alignment padding before the stats, and fields past the decoded prefix.
	var stats [192]byte
	binary.NativeEndian.PutUint16(stats[:], unix.TASKSTATS_VERSION)
	binary.NativeEndian.PutUint64(stats[152:], user)
	binary.NativeEndian.PutUint64(stats[160:], system)
	data, err := netlink.MarshalAttributes([]netlink.Attribute{
		{Type: identity, Data: binary.NativeEndian.AppendUint32(nil, id)},
		{Type: unix.TASKSTATS_TYPE_NULL},
		{Type: unix.TASKSTATS_TYPE_STATS, Data: stats[:]},
	})
	require.NoError(t, err)
	return netlink.Attribute{Type: aggregate, Data: data}
}

// TaskstatsMessage encodes the Generic Netlink header around exit attributes.
func TaskstatsMessage(t *testing.T, family uint16, sequence uint32, attributes ...netlink.Attribute) netlink.Message {
	t.Helper()
	payload, err := netlink.MarshalAttributes(attributes)
	require.NoError(t, err)
	generic := netlink.GenericMessage{Command: unix.TASKSTATS_CMD_NEW, Version: unix.TASKSTATS_GENL_VERSION, Data: payload}
	data, err := generic.MarshalBinary()
	require.NoError(t, err)
	return netlink.Message{Header: netlink.Header{Type: family, Sequence: sequence}, Data: data}
}

// TaskstatsAck builds a native capped NLMSG_ERROR response to a request.
func TaskstatsAck(t *testing.T, request netlink.Header, portID uint32) netlink.Message {
	t.Helper()
	echo, err := netlink.MarshalMessages([]netlink.Message{{Header: request}})
	require.NoError(t, err)
	return netlink.Message{
		Header: netlink.Header{Type: netlink.ErrorMessage, Flags: netlink.Capped, Sequence: request.Sequence, PortID: portID},
		Data:   append(binary.NativeEndian.AppendUint32(nil, 0), echo...),
	}
}
