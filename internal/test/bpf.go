//go:build linux

package test

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v2/bpf"
	"github.com/alexfalkowski/go-linux/v2/cgroup"
	"github.com/alexfalkowski/go-linux/v2/internal/test/bpffixture"
	"github.com/alexfalkowski/go-linux/v2/internal/testenv"
	"github.com/alexfalkowski/go-linux/v2/netlink"
	"github.com/alexfalkowski/go-linux/v2/netlink/route"
	"github.com/alexfalkowski/go-linux/v2/seccomp"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// RequireBPF selects the isolated BPF profile and probes its prerequisites.
func RequireBPF(t *testing.T) testenv.Options {
	t.Helper()
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != "bpf" {
		t.Skip("live eBPF verification requires profile=bpf")
	}
	report, err := testenv.Check(options)
	require.NoError(t, err)
	if report.Skip != "" {
		t.Skip(report.Skip)
	}
	return options
}

// LoadBPF loads the accounting fixture and registers collection cleanup.
func LoadBPF(t *testing.T) *bpf.Collection {
	t.Helper()
	RequireBPF(t)
	collection, err := bpf.Load(bpffixture.Accounting())
	require.NoError(t, err)
	Cleanup(t, collection)
	return collection
}

// BPFDescriptors observes open eBPF descriptors through procfs.
func BPFDescriptors(t *testing.T) map[int]string {
	t.Helper()
	descriptors := map[int]string{}
	for fd, target := range Descriptors(t) {
		if strings.HasPrefix(target, "anon_inode:") && strings.Contains(target, "bpf-") {
			descriptors[fd] = target
		}
	}
	return descriptors
}

// BPFMappingCount counts live BPF map mappings independently through procfs.
func BPFMappingCount(t *testing.T) int {
	t.Helper()
	data, err := os.ReadFile("/proc/self/maps")
	require.NoError(t, err)
	return strings.Count(string(data), "bpf-map")
}

// HoldNewBPFLink keeps another kernel reference to the link created since
// before until cleanup. The caller keeps the link open during duplication.
func HoldNewBPFLink(t *testing.T, before map[int]string) {
	t.Helper()
	fd := NewDescriptor(t, before)
	duplicate, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 1)
	require.NoError(t, err)
	OwnDescriptor(t, duplicate, "bpf-link")
}

// DenyBPFObjectInfo denies only metadata queries on the locked thread of the
// acquisition-limit subprocess. Descriptor duplication remains available.
func DenyBPFObjectInfo(t *testing.T) {
	t.Helper()
	require.Equal(t, "bpf-acquisition-limit", os.Args[len(os.Args)-1])
	filter := SeccompFilter(t, []seccomp.Instruction{
		{Code: seccomp.LoadWord, K: seccomp.SyscallOffset},
		{Code: seccomp.JumpEqual, K: unix.SYS_BPF, Jf: 3},
		{Code: seccomp.LoadWord, K: seccomp.ArgumentsOffset},
		{Code: seccomp.JumpEqual, K: unix.BPF_OBJ_GET_INFO_BY_FD, Jf: 1},
		{Code: seccomp.Return, K: uint32(seccomp.Errno) | uint32(unix.EPERM)},
		{Code: seccomp.Return, K: uint32(seccomp.Allow)},
	})
	require.NoError(t, filter.Load(seccomp.Options{Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges}))
}

// BPFGroup creates a test-owned group in the explicit BPF delegation.
func BPFGroup(t *testing.T) (*cgroup.Group, string) {
	t.Helper()
	options := RequireBPF(t)
	parent, err := cgroup.Open(options.Delegation)
	require.NoError(t, err)
	Cleanup(t, parent)
	name := "go-linux-bpf-" + strconv.Itoa(os.Getpid()) + "-" + t.Name()
	return CgroupChild(t, parent, name), filepath.Join(options.Delegation, name)
}

// BPFPacketChild runs one datagram exchange only when the command is the
// bounded workload child. It verifies its network namespace before mutation.
func BPFPacketChild(t *testing.T) bool {
	t.Helper()
	const marker = "bpf-traffic="
	parentNamespace, child := strings.CutPrefix(os.Args[len(os.Args)-1], marker)
	if !child {
		return false
	}
	RecordChildCoverage(t)
	current, err := os.Readlink("/proc/self/ns/net")
	require.NoError(t, err)
	require.NotEqual(t, parentNamespace, current, "UDP must stay in a private namespace")

	conn, err := route.Open(netlink.Options{})
	require.NoError(t, err)
	Cleanup(t, conn)
	link, err := net.InterfaceByName("lo")
	require.NoError(t, err)
	require.NoError(t, conn.ChangeLink(link.Index, route.LinkChange{Flags: route.Up, Change: route.Up}))

	address := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}
	server, err := net.ListenUDP("udp4", address)
	require.NoError(t, err)
	Cleanup(t, server)
	require.NoError(t, server.SetDeadline(time.Now().Add(3*time.Second)))
	client, err := net.DialUDP("udp4", nil, server.LocalAddr().(*net.UDPAddr))
	require.NoError(t, err)
	Cleanup(t, client)
	require.NoError(t, client.SetDeadline(time.Now().Add(3*time.Second)))

	payload := []byte("isolated eBPF accounting")
	written, err := client.Write(payload)
	require.NoError(t, err)
	require.Equal(t, len(payload), written)

	data := make([]byte, len(payload)+1)
	received, _, err := server.ReadFromUDP(data)
	require.NoError(t, err)
	require.Equal(t, payload, data[:received])
	return true
}

// RunBPFPacketChild starts and reaps the current test as a bounded workload
// in its own network namespace and in the supplied test-owned cgroup.
func RunBPFPacketChild(t *testing.T, group *cgroup.Group) {
	t.Helper()
	parent, err := os.Readlink("/proc/self/ns/net")
	require.NoError(t, err)
	ctx, command := Command(t, t.Name(), "--", "bpf-traffic="+parent)
	command.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNET}
	var output strings.Builder
	command.Stdout = &output
	command.Stderr = &output

	require.NoError(t, group.Start(command))
	err = command.Wait()
	require.NoError(t, ctx.Err(), "private UDP workload timed out")
	require.NoError(t, err, "%s", output.String())
}
