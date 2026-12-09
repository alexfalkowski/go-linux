//go:build linux

package test

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/cgroup"
	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/alexfalkowski/go-linux/v7/mmap"
	"github.com/alexfalkowski/go-linux/v7/procfs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// CurrentCgroup opens the current process's v2 group without changing it.
// The conventional cgroup mount must expose the process's membership path.
func CurrentCgroup(t *testing.T) *cgroup.Group {
	t.Helper()
	data, err := os.ReadFile("/proc/self/cgroup")
	require.NoError(t, err)
	for line := range strings.SplitSeq(string(data), "\n") {
		if path, found := strings.CutPrefix(line, "0::"); found {
			group, err := cgroup.Open(filepath.Join("/sys/fs/cgroup", path))
			require.NoError(t, err, "current cgroup must be visible in /sys/fs/cgroup")
			Cleanup(t, group)
			return group
		}
	}
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	const reason = "read-only cgroup tests require a visible v2 membership and /sys/fs/cgroup mount"
	require.False(t, options.Required(), reason)
	t.Skip(reason)
	return nil
}

// CgroupWithEvents selects a test-owned group in the cgroup profile, or the
// current group otherwise. Only unselected event coverage may skip when the
// current group is the real hierarchy root, which has no cgroup.events file.
func CgroupWithEvents(t *testing.T) *cgroup.Group {
	t.Helper()
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile == "cgroup" {
		return DelegatedCgroup(t)
	}

	group := CurrentCgroup(t)
	_, err = group.Events()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			t.Skip("current cgroup has no cgroup.events file; event coverage requires a non-root group")
		}
		require.NoError(t, err)
	}
	return group
}

// DelegatedCgroup creates one test-owned child of the explicitly selected
// delegation. It never changes the supplied parent's controllers or membership.
// Missing selected prerequisites skip only in optional mode; facility failures
// after selecting a valid directory always fail.
func DelegatedCgroup(t *testing.T) *cgroup.Group {
	t.Helper()
	group, _ := newDelegatedCgroup(t, cgroupDelegation(t))
	return group
}

// DelegatedCgroupWithPath also returns a path anchored to the open delegation
// for fixtures using native files or examples that acquire their own handle.
func DelegatedCgroupWithPath(t *testing.T) (*cgroup.Group, string) {
	t.Helper()
	directory := openCgroupDirectory(t, cgroupDelegation(t))
	path := "/proc/self/fd/" + strconv.FormatUint(uint64(directory.Fd()), 10)
	group, name := newDelegatedCgroup(t, path)
	return group, path + "/" + name
}

// DelegatedCgroupProcess runs the test in a bounded child and gives it a
// handle to a parent-owned fixture. The parent removes the group even if it
// has to kill the child. It returns nil to the parent on success.
func DelegatedCgroupProcess(t *testing.T) *cgroup.Group {
	t.Helper()

	const marker = "cgroup-isolated"
	if os.Args[len(os.Args)-1] != marker {
		_, path := DelegatedCgroupWithPath(t)
		ctx, command := Command(t, t.Name(), "--", marker)
		command.ExtraFiles = []*os.File{OpenFile(t, path)}
		output, err := command.CombinedOutput()
		require.NoError(t, ctx.Err(), "cgroup child exceeded its time bound")
		require.NoError(t, err, "isolated cgroup test: %s", output)
		return nil
	}

	return InheritedCgroup(t)
}

// InheritedCgroup opens an independent handle to the group passed to a
// DelegatedCgroupProcess child.
func InheritedCgroup(t *testing.T) *cgroup.Group {
	t.Helper()
	group, err := cgroup.Open("/proc/self/fd/" + strconv.Itoa(FileChildNumber))
	require.NoError(t, err)
	Cleanup(t, group)
	return group
}

// ReadCgroupControl reads a test-owned group's native file for independent ABI
// checks. Use a directory from DelegatedCgroupWithPath.
func ReadCgroupControl(path, name string) ([]byte, error) {
	return os.ReadFile(filepath.Join(path, name))
}

// ReclaimCgroupAnonOnly writes a single native swappiness=max request in a
// test-owned group and returns its write error for comparison with the Go API.
func ReclaimCgroupAnonOnly(t *testing.T, path string, bytes uint64) error {
	t.Helper()

	file, err := os.OpenFile(filepath.Join(path, "memory.reclaim"), os.O_WRONLY, 0)
	require.NoError(t, err)
	Cleanup(t, file)

	command := strconv.FormatUint(bytes, 10) + " swappiness=max"
	n, err := unix.Write(int(file.Fd()), []byte(command))
	if err != nil {
		return err
	}
	require.Equal(t, len(command), n)
	return nil
}

// CgroupMemoryEventsAreLocal reports whether the mount's memory_localevents
// option limits event counters to their originating group.
func CgroupMemoryEventsAreLocal(t *testing.T, path string) bool {
	t.Helper()
	return cgroupMountHasOption(t, path, "memory_localevents")
}

// CgroupPIDsEventsAreLocal reports whether pids_localevents attributes failures
// to the forking group instead of the group whose limit was reached.
func CgroupPIDsEventsAreLocal(t *testing.T, path string) bool {
	t.Helper()
	return cgroupMountHasOption(t, path, "pids_localevents")
}

// ThreadedCgroup creates a test-owned threaded child for native topology checks.
func ThreadedCgroup(t *testing.T) *cgroup.Group {
	t.Helper()
	parent, path := DelegatedCgroupWithPath(t)
	child := CgroupChild(t, parent, "threaded")
	directory := openCgroupDirectory(t, path+"/threaded")
	fd, err := unix.Openat(int(directory.Fd()), "cgroup.type", unix.O_WRONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	require.NoError(t, err)
	control := os.NewFile(uintptr(fd), "cgroup.type")
	Cleanup(t, control)

	const threaded = "threaded"
	written, err := io.WriteString(control, threaded)
	require.NoError(t, err)
	require.Equal(t, len(threaded), written)
	require.NoError(t, control.Close())
	return child
}

// CgroupChild creates a child and registers handle/directory cleanup in order.
func CgroupChild(t *testing.T, parent *cgroup.Group, name string) *cgroup.Group {
	t.Helper()
	child, err := parent.New(name)
	require.NoError(t, err)
	t.Cleanup(func() {
		if err := parent.Remove(name); !errors.Is(err, os.ErrNotExist) {
			require.NoError(t, err)
		}
	})
	Cleanup(t, child)
	return child
}

// CgroupWithController creates an empty leaf with one explicitly enabled
// controller. Its test-owned parent and both handles are cleaned up in order.
func CgroupWithController(t *testing.T, controller cgroup.Controller) *cgroup.Group {
	t.Helper()
	parent := DelegatedCgroup(t)
	require.NoError(t, parent.SetControllers([]cgroup.Controller{controller}, nil))
	return CgroupChild(t, parent, "leaf")
}

// CgroupWatcher creates a watcher with cleanup and bounded notification waits.
func CgroupWatcher(t *testing.T, group *cgroup.Group) *cgroup.EventWatcher {
	t.Helper()
	watcher, err := group.WatchEvents()
	require.NoError(t, err)
	Cleanup(t, watcher)
	require.NoError(t, watcher.SetReadDeadline(time.Now().Add(5*time.Second)))
	return watcher
}

// StartCgroupWorkload waits for a bounded command's readiness byte before
// returning its input. The caller migrates the process, then writes a newline
// to release its workload. Closing input releases any final memory hold.
func StartCgroupWorkload(t *testing.T, command *exec.Cmd) io.WriteCloser {
	t.Helper()
	input, _ := StartCgroupWorkloadWithOutput(t, command)
	return input
}

// StartCgroupWorkloadWithOutput retains the output to read later workload
// milestones after the initial readiness byte and migration.
func StartCgroupWorkloadWithOutput(t *testing.T, command *exec.Cmd) (io.WriteCloser, *os.File) {
	t.Helper()
	input, err := command.StdinPipe()
	require.NoError(t, err)
	Cleanup(t, input)
	output := CaptureCommand(t, command)
	var ready [1]byte
	_, err = io.ReadFull(output, ready[:])
	require.NoError(t, err, "workload must announce readiness before migration")
	require.Equal(t, byte(1), ready[0], "workload must use the readiness protocol")
	return input, output
}

// StartCgroupForkWorkload starts a bounded shell that attempts child creation
// once prompted by a line on the input pipe. Callers reap it with command.Wait.
func StartCgroupForkWorkload(t *testing.T) (context.Context, *exec.Cmd, io.WriteCloser) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	command := exec.CommandContext(ctx, "/bin/sh", "-c", `printf '\001'; read -r start; /bin/true & wait "$!"`)
	input := StartCgroupWorkload(t, command)
	return ctx, command, input
}

// ChargeCgroupFileCache writes and syncs 16 MiB after migrating the writer to
// group. It waits for the charge and returns a mapping and its resident page
// count so the caller can observe eviction without reading the file.
func ChargeCgroupFileCache(t *testing.T, group *cgroup.Group) (*mmap.Region, int) {
	t.Helper()

	const fileSize = 16 << 20
	file := TempFile(t, 0)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "/bin/sh", "-c",
		`printf '\001'; read -r start || exit; exec dd if=/dev/zero bs=1M count=16 conv=fsync status=none >&3`)
	command.ExtraFiles = []*os.File{file}
	input := StartCgroupWorkload(t, command)
	require.NoError(t, group.AddProcess(command.Process.Pid))

	_, err := io.WriteString(input, "\n")
	require.NoError(t, err)
	require.NoError(t, command.Wait())
	require.NoError(t, ctx.Err())

	// Linux can batch memory.stat updates after the writer exits.
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		stats, err := group.MemoryStat()
		require.NoError(collect, err)
		require.GreaterOrEqual(collect, stats["file"], uint64(fileSize/2))
	}, 5*time.Second, 10*time.Millisecond)

	region := Mapping(t, file, 0, fileSize, mmap.Options{Protection: mmap.Read})
	resident := ResidentPages(t, region)
	require.GreaterOrEqual(t, resident, fileSize/2/os.Getpagesize(), "the fixture must have reclaimable file pages")
	return region, resident
}

// CgroupWorkloadChild serves bounded CPU and memory workers in the current test
// binary. Initialization precedes readiness so new memory charges follow the
// parent's explicit migration. Memory pressure is capped at a 64-MiB mapping.
func CgroupWorkloadChild(t *testing.T) {
	t.Helper()
	mode := os.Args[len(os.Args)-1]
	if mode != "cgroup-cpu" && mode != "cgroup-memory" {
		return
	}

	time.AfterFunc(15*time.Second, func() {
		os.Exit(125)
	})

	var region *mmap.Region
	if mode == "cgroup-memory" {
		region = Anonymous(t, 64<<20, mmap.Options{Protection: mmap.Read | mmap.Write})
	}

	_, err := os.Stdout.Write([]byte{1})
	require.NoError(t, err)
	var start [1]byte
	_, err = io.ReadFull(os.Stdin, start[:])
	require.NoError(t, err)

	if mode == "cgroup-cpu" {
		until := time.Now().Add(2 * time.Second)
		for time.Now().Before(until) {
		}
		return
	}

	data := region.Bytes()
	for offset := 0; offset < len(data); offset += os.Getpagesize() {
		data[offset] = 1
	}
	_, err = io.Copy(io.Discard, os.Stdin)
	require.NoError(t, err)
}

// CgroupAllowedIDs reads the kernel's placement mask for a managed process.
func CgroupAllowedIDs(t *testing.T, pid int, field string) cgroup.IDSet {
	t.Helper()

	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	require.NoError(t, err)
	for line := range strings.SplitSeq(string(data), "\n") {
		name, value, found := strings.Cut(line, ":")
		if found && name == field {
			var ids cgroup.IDSet
			require.NoError(t, ids.UnmarshalText([]byte(value)))
			return ids
		}
	}
	require.FailNow(t, "missing Linux placement mask", "%s", field)
	return nil
}

// CgroupIOFixture returns the explicitly selected disposable block device.
func CgroupIOFixture(t *testing.T) (string, cgroup.Device) {
	t.Helper()

	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != "cgroup" || options.CgroupIODevice == "" {
		t.Skip("storage-backed I/O coverage requires a selected disposable block device")
	}

	var stat unix.Stat_t
	require.NoError(t, unix.Stat(options.CgroupIODevice, &stat))
	require.EqualValues(t, unix.S_IFBLK, stat.Mode&unix.S_IFMT)
	return options.CgroupIODevice, cgroup.Device{Major: unix.Major(stat.Rdev), Minor: unix.Minor(stat.Rdev)}
}

func cgroupMountHasOption(t *testing.T, path, option string) bool {
	t.Helper()
	_, mountID := MountIdentity(t, path)
	fs, err := procfs.Open("/proc")
	require.NoError(t, err)
	process, err := fs.Process(os.Getpid())
	require.NoError(t, err)
	mounts, err := process.Mounts()
	require.NoError(t, err)

	for _, mount := range mounts {
		if mount.ID == int(mountID) {
			require.Equal(t, "cgroup2", mount.Filesystem)
			_, present := mount.SuperOptions[option]
			return present
		}
	}
	require.FailNow(t, "cgroup mount is missing from mountinfo")
	return false
}

func cgroupDelegation(t *testing.T) string {
	t.Helper()
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != "cgroup" {
		t.Skip("live cgroup mutations require profile=cgroup delegation=/absolute/delegated/path")
	}
	if options.Delegation == "" {
		require.False(t, options.Required(), "profile=cgroup requires delegation=/absolute/delegated/path")
		t.Skip("profile=cgroup has no explicitly delegated subtree")
	}
	return options.Delegation
}

func newDelegatedCgroup(t *testing.T, path string) (*cgroup.Group, string) {
	t.Helper()
	parent, err := cgroup.Open(path)
	require.NoError(t, err)
	Cleanup(t, parent)
	controllers, err := parent.SubtreeControl()
	require.NoError(t, err)
	for _, controller := range []cgroup.Controller{cgroup.CPU, cgroup.Memory, cgroup.PIDs} {
		require.Contains(t, controllers, controller, "delegator must enable the selected controller for children")
	}
	name := "go-linux-" + strconv.Itoa(os.Getpid()) + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	group, err := parent.New(name)
	require.NoError(t, err, "create test-owned child inside explicit delegation")
	t.Cleanup(func() {
		require.NoError(t, parent.Remove(name), "test-owned subtree must be empty after cleanup")
	})
	Cleanup(t, group)
	return group, name
}

func openCgroupDirectory(t *testing.T, path string) *os.File {
	t.Helper()
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	require.NoError(t, err)
	directory := os.NewFile(uintptr(fd), path)
	Cleanup(t, directory)

	var stat unix.Statfs_t
	require.NoError(t, unix.Fstatfs(fd, &stat))
	require.EqualValues(t, unix.CGROUP2_SUPER_MAGIC, stat.Type, "the fixture directory must be on cgroup v2")
	return directory
}
