//go:build linux

package cgroup_test

import (
	"flag"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/capability"
	"github.com/alexfalkowski/go-linux/v7/cgroup"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/landlock"
	"github.com/alexfalkowski/go-linux/v7/mount"
	"github.com/alexfalkowski/go-linux/v7/namespace"
	"github.com/alexfalkowski/go-linux/v7/netlink/route"
	"github.com/alexfalkowski/go-linux/v7/process"
	"github.com/stretchr/testify/require"
)

const (
	containerSupervisor = "container-supervisor"
	containerInit       = "container-init"
	containerComplete   = "verified container lifecycle"
	containerContents   = "prepared rootfs"
)

func TestContainerLifecycle(t *testing.T) {
	args := flag.Args()
	if len(args) != 0 {
		require.Len(t, args, 3)
		switch args[0] {
		case containerSupervisor:
			runContainerSupervisor(t, args[1], args[2])
			t.Log(containerComplete)
		case containerInit:
			runContainerInit(t, args[1], args[2])
		default:
			require.FailNow(t, "unknown container lifecycle fixture role", args[0])
		}
		return
	}

	group, path := test.DelegatedCgroupWithPath(t)
	groupPath, err := filepath.EvalSymlinks(path)
	require.NoError(t, err)
	workDir := t.TempDir()
	cleanFailedWorkload := func() {
		if t.Failed() && test.Value(t, group.Events).Populated {
			require.NoError(t, group.Kill())
			empty := func() bool {
				state, err := group.Events()
				return err == nil && !state.Populated
			}
			require.Eventually(t, empty, 5*time.Second, 10*time.Millisecond)
		}
	}
	t.Cleanup(cleanFailedWorkload)

	parentNetwork := test.NamespacePath(os.Getpid(), "net")
	ctx, command := test.Command(t, t.Name(), "-test.v", "--", containerSupervisor, groupPath, parentNetwork)
	command.Dir = workDir
	output, err := test.RunContainerSupervisor(t, command)
	require.NoError(t, ctx.Err(), "container supervisor exceeded its time bound: %s", output)
	require.NoError(t, err, "container supervisor: %s", output)
	require.Contains(t, string(output), containerComplete)
	require.False(t, test.Value(t, group.Events).Populated, "the delegated group is empty after shutdown")
}

func TestOrphanFixture(t *testing.T) {
	test.OrphanFixture(t)
}

func runContainerSupervisor(t *testing.T, groupPath, parentNetwork string) {
	t.Helper()
	test.RequireCurrentPIDNamespaceProcfs(t)
	outside := test.OpenNamespace(t, parentNetwork)
	supervisor := test.Namespace(t, namespace.Network)
	same, err := supervisor.Equal(outside)
	require.NoError(t, err)
	require.False(t, same, "veth setup requires an isolated supervisor network")

	group, err := cgroup.Open(groupPath)
	require.NoError(t, err)
	test.Cleanup(t, group)
	require.NoError(t, group.SetPIDsMax(256))

	conn := test.Route(t)
	require.NoError(t, conn.AddVeth(route.VethConfig{Name: "host0", PeerName: "guest0"}))
	hostIP := netip.MustParsePrefix("192.0.2.1/24")
	configureContainerLink(t, conn, "host0", hostIP)
	listener := test.ListenUDP(t, hostIP.Addr())
	address := listener.LocalAddr().String()

	ctx, command := test.Command(t, t.Name(), "--", containerInit, filepath.Base(groupPath), address)
	input, err := command.StdinPipe()
	require.NoError(t, err)
	test.Cleanup(t, input)
	startContainerInit(t, group, command)
	require.Equal(t, []int{command.Process.Pid}, test.Value(t, group.Processes))

	target := connectContainerNetwork(t, conn, supervisor, command.Process.Pid)
	_, err = io.WriteString(input, "C")
	require.NoError(t, err)
	err = command.Wait()
	require.NoError(t, ctx.Err(), "container init exceeded its time bound")
	require.NoError(t, err, "container init")
	checkContainerPacket(t, listener)
	require.NoError(t, target.Close()) // Keep the veth alive until the datagram is received.
	linkRemoved := func() bool {
		interfaces, err := net.Interfaces()
		return err == nil && !slices.ContainsFunc(interfaces, containerHostLink)
	}
	require.Eventually(t, linkRemoved, 5*time.Second, 10*time.Millisecond, "namespace exit must delete both veth ends")
}

func startContainerInit(t *testing.T, group *cgroup.Group, command *exec.Cmd) {
	t.Helper()
	test.IsolateContainerInit(command)
	command.Env = append(command.Environ(), "TMPDIR=/tmp")
	ready, writer := test.Pipe(t)
	command.ExtraFiles = []*os.File{writer}
	command.Stdout, command.Stderr = os.Stdout, os.Stderr
	test.CleanupCommand(t, command)
	require.NoError(t, group.Start(command))
	require.NoError(t, writer.Close())

	require.NoError(t, ready.SetReadDeadline(time.Now().Add(5*time.Second)))
	require.Equal(t, byte('R'), test.ChildMarker(t, ready), "container init readiness")
}

func connectContainerNetwork(t *testing.T, conn *route.Conn, supervisor *namespace.Handle, procPID int) *namespace.Handle {
	t.Helper()
	peer := test.RouteLink(t, conn, "guest0")
	targetPath := test.NamespacePath(procPID, "net")
	target := test.OpenNamespace(t, targetPath)
	same, err := supervisor.Equal(target)
	require.NoError(t, err)
	require.False(t, same, "veth peer must move into the init network namespace")
	parentMount := test.Namespace(t, namespace.Mount)
	childMountPath := test.NamespacePath(procPID, "mnt")
	childMount := test.OpenNamespace(t, childMountPath)
	same, err = parentMount.Equal(childMount)
	require.NoError(t, err)
	require.False(t, same, "root activation requires an isolated mount namespace")
	require.NoError(t, childMount.Close())
	require.NoError(t, conn.MoveLink(peer.Index, target, route.LinkMove{Name: "eth0"}))
	return target
}

func runContainerInit(t *testing.T, groupName, address string) {
	t.Helper()
	require.Equal(t, 1, os.Getpid())
	require.Zero(t, os.Getuid())
	require.Zero(t, os.Getgid())
	membership, err := os.ReadFile("/proc/self/cgroup")
	require.NoError(t, err)
	_, unified, found := strings.Cut("\n"+string(membership), "\n0::")
	require.True(t, found, "unified membership missing from %s", membership)
	path, _, _ := strings.Cut(unified, "\n")
	require.Equal(t, groupName, filepath.Base(path), "initial cgroup: %s", membership)
	ready := test.OwnDescriptor(t, test.FileChildNumber, "container-ready")
	_, err = io.WriteString(ready, "R")
	require.NoError(t, err)
	require.NoError(t, ready.Close())
	require.Equal(t, byte('C'), test.ChildMarker(t, os.Stdin))
	conn := test.Route(t)
	configureContainerLink(t, conn, "eth0", netip.MustParsePrefix("192.0.2.2/24"))
	// Start the orphan fixture while the test executable and its loader are
	// reachable. It will remain blocked until the restricted workload finishes.
	orphan, release := test.Orphan(t)
	require.False(t, test.Value(t, process.IsChildSubreaper))

	runtime.LockOSThread() // Retire the restricted thread when this test returns.
	prepareContainerRoot(t)
	contents := readRestrictedContainerRoot(t)
	endpoint, err := netip.ParseAddrPort(address)
	require.NoError(t, err)
	client, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(endpoint))
	require.NoError(t, err)
	test.Cleanup(t, client)
	_, err = client.Write(contents)
	require.NoError(t, err)

	_, err = release.Write([]byte{23})
	require.NoError(t, err)
	reaped, err := process.Wait()
	require.NoError(t, err)
	require.Equal(t, process.Exit{PID: orphan, Code: 23}, reaped)
	_, err = process.Wait()
	require.ErrorIs(t, err, test.ErrNoChild)
}

func prepareContainerRoot(t *testing.T) {
	t.Helper()
	require.NoError(t, mount.SetPropagation(nil, "/", mount.Private, mount.MountTree))
	require.NoError(t, os.Mkdir("rootfs", 0o700))
	root := test.Mount(t)
	require.NoError(t, root.Attach(nil, "rootfs"))
	require.NoError(t, root.Close())
	require.NoError(t, os.Mkdir("rootfs/old-root", 0o700))
	require.NoError(t, os.Mkdir("rootfs/tmp", 0o700))
	require.NoError(t, os.WriteFile("rootfs/contents", []byte(containerContents), 0o600))
	prepared, err := os.Stat("rootfs")
	require.NoError(t, err)

	require.NoError(t, mount.PivotRoot("rootfs", "rootfs/old-root"))
	require.NoError(t, os.Chdir("/")) //nolint:usetesting // The old working directory disappears after the pivot.
	require.NoError(t, mount.Unmount("/old-root", mount.Detach))
	require.NoError(t, os.Remove("/old-root"))
	active, err := os.Stat("/")
	require.NoError(t, err)
	require.True(t, os.SameFile(prepared, active), "the prepared mount is the active root")
}

func readRestrictedContainerRoot(t *testing.T) []byte {
	t.Helper()
	require.NotZero(t, test.Value(t, capability.Current).Effective&capability.SysAdmin)
	require.NoError(t, capability.SetCurrent(capability.Sets{}))
	require.Zero(t, test.Value(t, capability.Current))
	ruleset, err := landlock.New(landlock.Config{HandledFS: landlock.WriteFile})
	require.NoError(t, err)
	test.Cleanup(t, ruleset)
	require.NoError(t, ruleset.Restrict(landlock.Options{
		Synchronization: landlock.CallingThread,
		Privileges:      landlock.SetNoNewPrivileges,
	}))
	require.True(t, test.NoNewPrivileges(t))
	require.ErrorIs(t, os.WriteFile("/contents", []byte("changed"), 0o600), os.ErrPermission)
	contents, err := os.ReadFile("/contents")
	require.NoError(t, err)
	require.Equal(t, containerContents, string(contents))
	return contents
}

func configureContainerLink(t *testing.T, conn *route.Conn, name string, prefix netip.Prefix) {
	t.Helper()
	link := test.RouteLink(t, conn, name)
	require.NoError(t, conn.AddAddress(route.AddressConfig{Index: link.Index, Prefix: prefix}))
	require.NoError(t, conn.ChangeLink(link.Index, route.LinkChange{Flags: route.Up, Change: route.Up}))
}

func checkContainerPacket(t *testing.T, listener *net.UDPConn) {
	t.Helper()
	require.NoError(t, listener.SetReadDeadline(time.Now().Add(5*time.Second)))
	var message [64]byte
	n, from, err := listener.ReadFromUDPAddrPort(message[:])
	require.NoError(t, err, "read from the container's veth peer")
	require.Equal(t, netip.MustParseAddr("192.0.2.2"), from.Addr())
	require.Equal(t, containerContents, string(message[:n]))
}

func containerHostLink(link net.Interface) bool {
	return link.Name == "host0"
}
