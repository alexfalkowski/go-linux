//go:build linux

package testenv_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/capability"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/alexfalkowski/go-linux/v7/seccomp"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	// Model a stuck probe child. The parent must kill and reap it before
	// this fallback expires, even when prerequisites are optional.
	if os.Getenv("GO_LINUX_TEST_STALL_PROBE_PARENT") == strconv.Itoa(os.Getppid()) {
		time.Sleep(15 * time.Second)
	}
	testenv.RunIOUringProbeChild()
	os.Exit(m.Run())
}

func TestIOUringProbeTimeoutFailsAndRemovesTemporaryFile(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("TMPDIR", directory)
	t.Setenv("GO_LINUX_TEST_STALL_PROBE_PARENT", strconv.Itoa(os.Getpid()))

	report, err := testenv.Check(testenv.Options{Profile: "uring"})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Empty(t, report.Skip)
	require.Contains(t, report.IOUringProbe, "deadline exceeded")

	files, err := os.ReadDir(directory)
	require.NoError(t, err)
	require.Empty(t, files)
}

func TestIOUringSetupDenialSkipsOnlyOptionalVerification(t *testing.T) {
	if !test.SeccompProcess(t) {
		return
	}

	test.RecordChildCoverage(t)
	test.LockThread()
	filter := test.SeccompErrnoFilter(t, test.IOUringSetupSyscall, test.ErrPermissionDenied)
	require.NoError(t, filter.Load(seccomp.Options{Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges}))

	optional, err := testenv.Check(testenv.Options{Profile: "uring"})
	require.NoError(t, err)
	require.Contains(t, optional.Skip, "io_uring_setup")

	required, err := testenv.Check(testenv.Options{Profile: "uring", Prerequisites: testenv.FailUnavailable})
	require.ErrorIs(t, err, test.ErrPermissionDenied)
	require.Empty(t, required.Skip)
}

func TestIOUringRegistrationDenialLeavesOrdinaryCoverageAvailable(t *testing.T) {
	if !test.IOUringProcess(t, testenv.OrdinaryIO) {
		return
	}

	test.LockThread()
	test.RefuseIOUringRegister(t)

	ordinary, err := testenv.Check(testenv.Options{Profile: "uring", IOUringCoverage: testenv.OrdinaryIO})
	require.NoError(t, err)
	require.Empty(t, ordinary.Skip)
	require.Equal(t, "available", ordinary.IOUringProbe)

	// Run on the thread that installed the filter. Each Check starts its
	// probe child synchronously so the child inherits that thread's filter.
	for _, scenario := range []struct {
		name     string
		coverage testenv.IOUringCoverage
	}{
		{name: "fixed I/O", coverage: testenv.IncludeFixedIO},
		{name: "cancellation", coverage: testenv.CancellationIO},
		{name: "eventfd", coverage: testenv.EventFDIO},
	} {
		optional, err := testenv.Check(testenv.Options{Profile: "uring", IOUringCoverage: scenario.coverage})
		require.NoError(t, err, "%s", scenario.name)
		require.Contains(t, optional.Skip, "io_uring_register", "%s", scenario.name)
	}

	required, err := testenv.Check(testenv.Options{Profile: "uring", Prerequisites: testenv.FailUnavailable})
	require.ErrorIs(t, err, test.ErrPermissionDenied)
	require.Empty(t, required.Skip)
}

func TestMissingFixedVectorOpcodesSkipOnlyOptionalVectorCoverage(t *testing.T) {
	if !test.IOUringProcess(t, testenv.IncludeFixedIO) {
		return
	}
	test.RequireIOUring(t, testenv.CancellationIO)

	test.LockThread()
	test.LimitIOUringOpcodeProbes(t)

	scalar, err := testenv.Check(testenv.Options{Profile: "uring", IOUringCoverage: testenv.IncludeFixedIO})
	require.NoError(t, err)
	require.Equal(t, "available", scalar.IOUringProbe)
	cancel, err := testenv.Check(testenv.Options{Profile: "uring", IOUringCoverage: testenv.CancellationIO})
	require.NoError(t, err)
	require.Equal(t, "available", cancel.IOUringProbe)

	options := testenv.Options{Profile: "uring", IOUringCoverage: testenv.IncludeFixedVectorIO}
	optional, err := testenv.Check(options)
	require.NoError(t, err)
	require.Contains(t, optional.Skip, "io_uring_register probe")

	options.Prerequisites = testenv.FailUnavailable
	required, err := testenv.Check(options)
	require.ErrorIs(t, err, test.ErrNotSupported)
	require.Empty(t, required.Skip)
}

func TestSelectedProfileMeetsRunnerRequirements(t *testing.T) {
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)

	report, err := testenv.Check(options)
	encoded, encodeErr := json.Marshal(report)
	require.NoError(t, encodeErr)

	t.Log(string(encoded))
	require.NoError(t, err)

	if report.Skip != "" {
		t.Skip(report.Skip)
	}
}

func TestDiscoveryIdentifiesTheRunningProcess(t *testing.T) {
	report, err := testenv.Check(testenv.Options{})
	require.NoError(t, err)

	for _, scenario := range []struct {
		name string
		got  string
		want string
	}{
		{name: "Go version", got: report.Go, want: runtime.Version()},
		{name: "architecture", got: report.Architecture, want: runtime.GOARCH},
		{name: "user ID", got: strconv.Itoa(report.UID), want: strconv.Itoa(os.Getuid())},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			require.Equal(t, scenario.want, scenario.got)
		})
	}
}

func TestDiscoveryReportsKernelAndCapabilityPrerequisites(t *testing.T) {
	report, err := testenv.Check(testenv.Options{})
	require.NoError(t, err)

	for _, scenario := range []struct {
		name  string
		value string
	}{
		{name: "kernel release", value: report.Kernel},
		{name: "machine architecture", value: report.Machine},
		{name: "effective capabilities", value: report.Status["CapEff"]},
		{name: "bounding capabilities", value: report.Status["CapBnd"]},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			require.NotEmpty(t, scenario.value)
		})
	}
}

func TestRootlessDiscoveryDoesNotRequireNamespaces(t *testing.T) {
	report, err := testenv.Check(testenv.Options{})
	require.NoError(t, err)
	require.Equal(t, "rootless", report.Profile)
	require.Empty(t, report.Skip, "an unavailable optional namespace probe must not skip ordinary-user coverage")
}

func TestDiscoveryLeavesTheCallingMountNamespaceUnchanged(t *testing.T) {
	before, err := os.Readlink("/proc/self/ns/mnt")
	require.NoError(t, err)

	report, err := testenv.Check(testenv.Options{})
	require.NoError(t, err)

	after, err := os.Readlink("/proc/self/ns/mnt")
	require.NoError(t, err)
	require.Equal(t, before, after)
	require.Equal(t, before, report.Namespaces["mnt"])
}

func TestUnavailableNamespacesSkipOnlyWhenOptional(t *testing.T) {
	optional, err := testenv.Check(testenv.Options{Profile: "namespaces"})
	require.NoError(t, err)

	required, err := testenv.Check(testenv.Options{Profile: "namespaces", Prerequisites: testenv.FailUnavailable})
	require.Empty(t, required.Skip, "required coverage must never report a skip")

	if optional.NamespaceError == "" {
		require.NoError(t, err, "available namespaces must run in both modes")
		require.Empty(t, optional.Skip)
		return
	}

	require.NotEmpty(t, optional.Skip, "optional coverage must explain the missing prerequisite")
	require.Error(t, err, "required coverage must fail the same missing prerequisite")
}

func TestSchedulingProfileRejectsCapabilitiesInAChildUserNamespace(t *testing.T) {
	if !test.NamespaceProcess(t) {
		return
	}

	sets, err := capability.Current()
	require.NoError(t, err)
	require.NotZero(t, sets.Effective&capability.SysNice, "the child must hold CAP_SYS_NICE in its user namespace")

	optional, err := testenv.Check(testenv.Options{Profile: "sched"})
	require.NoError(t, err)
	require.Contains(t, optional.Skip, "initial user namespace")

	required, err := testenv.Check(testenv.Options{Profile: "sched", Prerequisites: testenv.FailUnavailable})
	require.ErrorContains(t, err, "initial user namespace")
	require.Empty(t, required.Skip)
}

func TestRunnerArchitectureMismatchFailsEvenWhenOptional(t *testing.T) {
	var architecture string
	if runtime.GOARCH == "arm64" {
		architecture = "amd64"
	} else {
		architecture = "arm64"
	}

	_, err := testenv.Check(testenv.Options{Architecture: architecture})
	require.Error(t, err)
}

func TestHostKernelSelectionKeepsPrerequisitesRequired(t *testing.T) {
	t.Setenv("GO_LINUX_TEST_RUNNER_KERNEL", "host")
	t.Setenv("GO_LINUX_TEST_REQUIRED", "")
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	require.Equal(t, testenv.ObserveHostKernel, options.Kernel)
	require.True(t, options.Required())
}

func TestInvalidVerificationSettingsFailBeforeProbing(t *testing.T) {
	for _, scenario := range []struct{ name, setting string }{
		{name: "profile", setting: "GO_LINUX_TEST_PROFILE"},
		{name: "required prerequisites", setting: "GO_LINUX_TEST_REQUIRED"},
		{name: "architecture", setting: "GO_LINUX_TEST_ARCH"},
		{name: "runner kernel", setting: "GO_LINUX_TEST_RUNNER_KERNEL"},
		{name: "delegation", setting: "GO_LINUX_TEST_CGROUP"},
		{name: "hugetlb pool", setting: "GO_LINUX_TEST_CGROUP_HUGETLB_POOL"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Setenv(scenario.setting, "invalid-setting")
			_, err := testenv.FromEnvironment()
			require.Error(t, err)
		})
	}
}

func TestMissingProbeExecutableFailsInsteadOfSkipping(t *testing.T) {
	uname, err := exec.LookPath("uname")
	require.NoError(t, err)

	directory := t.TempDir()
	require.NoError(t, os.Symlink(uname, filepath.Join(directory, "uname")))

	// uname remains available; the namespace probe's true executable does not.
	t.Setenv("PATH", directory)
	report, err := testenv.Check(testenv.Options{Profile: "namespaces"})
	require.ErrorIs(t, err, exec.ErrNotFound)
	require.Empty(t, report.Skip)
	require.Equal(t, "error", report.NamespaceProbe)
}

func TestUnsetVerificationSettingsRequireRootlessCoverage(t *testing.T) {
	for _, name := range []string{
		"GO_LINUX_TEST_PROFILE", "GO_LINUX_TEST_REQUIRED", "GO_LINUX_TEST_ARCH",
		"GO_LINUX_TEST_RUNNER_KERNEL",
		"GO_LINUX_TEST_CGROUP", "GO_LINUX_TEST_CGROUP_HUGETLB_POOL",
		"GO_LINUX_TEST_CGROUP_RDMA_DEVICE", "GO_LINUX_TEST_CGROUP_IO_DEVICE", "GO_LINUX_TEST_CGROUP_MISC_SEV",
		"GO_LINUX_TEST_CGROUP_DMEM_FIXTURE",
	} {
		t.Setenv(name, "")
	}

	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	require.Equal(t, testenv.Options{Profile: "rootless", Prerequisites: testenv.FailUnavailable, Kernel: testenv.RequirePinnedKernel}, options)

	t.Setenv("GO_LINUX_TEST_REQUIRED", "false")
	options, err = testenv.FromEnvironment()
	require.NoError(t, err)
	require.Equal(t, testenv.Options{Profile: "rootless", Prerequisites: testenv.SkipUnavailable, Kernel: testenv.RequirePinnedKernel}, options)
}

func TestMiscSEVSelectionIsExplicit(t *testing.T) {
	t.Setenv("GO_LINUX_TEST_CGROUP_MISC_SEV", "true")
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	require.Equal(t, testenv.IncludeSEVAccounting, options.MiscCoverage)

	t.Setenv("GO_LINUX_TEST_CGROUP_MISC_SEV", "yes")
	_, err = testenv.FromEnvironment()
	require.ErrorContains(t, err, "misc-sev must be true or false")
}

func TestDmemFixtureSelectionIsExplicit(t *testing.T) {
	t.Setenv("GO_LINUX_TEST_CGROUP_DMEM_FIXTURE", "true")
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	require.Equal(t, testenv.IncludeDmemFixture, options.DmemCoverage)

	t.Setenv("GO_LINUX_TEST_CGROUP_DMEM_FIXTURE", "yes")
	_, err = testenv.FromEnvironment()
	require.ErrorContains(t, err, "dmem-fixture must be true or false")
}

func TestCgroupProfileRequiresExplicitDelegation(t *testing.T) {
	optional, err := testenv.Check(testenv.Options{Profile: "cgroup"})
	require.NoError(t, err)
	require.NotEmpty(t, optional.Skip)
	require.Equal(t, "not-run", optional.NamespaceProbe, "cgroup discovery must not require namespace creation")

	required, err := testenv.Check(testenv.Options{Profile: "cgroup", Prerequisites: testenv.FailUnavailable})
	require.Error(t, err)
	require.Empty(t, required.Skip, "required coverage must fail instead of skipping")
}

func TestCgroupProfileRejectsInvalidDelegation(t *testing.T) {
	_, err := testenv.Check(testenv.Options{Profile: "cgroup", Delegation: "relative/path"})
	require.Error(t, err)

	_, err = testenv.Check(testenv.Options{Profile: "cgroup", Delegation: t.TempDir()})
	require.ErrorIs(t, err, os.ErrInvalid)
	_, err = testenv.Check(testenv.Options{Profile: "cgroup", Delegation: filepath.Join(t.TempDir(), "missing")})
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestCgroupProfileRejectsInvalidStorageFixture(t *testing.T) {
	_, err := testenv.Check(testenv.Options{Profile: "cgroup", CgroupIODevice: "relative-device"})
	require.ErrorContains(t, err, "absolute disposable block device")

	_, err = testenv.Check(testenv.Options{Profile: "cgroup", Delegation: "/sys/fs/cgroup", CgroupIODevice: "/dev/null"})
	require.ErrorContains(t, err, "must be a disposable block device")
}

func TestCgroupProfileRejectsRelativeRDMAFixture(t *testing.T) {
	_, err := testenv.Check(testenv.Options{Profile: "cgroup", CgroupRDMADevice: "uverbs0"})
	require.ErrorContains(t, err, "absolute uverbs character device path")
}

func TestOpenRDMADeviceRejectsOtherCharacterDevices(t *testing.T) {
	path := filepath.Join(t.TempDir(), "uverbs0")
	require.NoError(t, os.Symlink(os.DevNull, path))

	device, _, err := testenv.OpenRDMADevice(path)
	require.ErrorContains(t, err, "must belong to the infiniband_verbs subsystem")
	require.Nil(t, device)
}

func TestCgroupDiscoveryReadsWithoutMutation(t *testing.T) {
	before, err := os.ReadFile("/sys/fs/cgroup/cgroup.subtree_control")
	require.NoError(t, err)

	report, err := testenv.Check(testenv.Options{Profile: "cgroup", Delegation: "/sys/fs/cgroup", Prerequisites: testenv.FailUnavailable})
	require.NoError(t, err)
	require.Contains(t, report.Controllers, "delegation/cgroup.controllers")
	require.Contains(t, report.Controllers, "delegation/cgroup.subtree_control")
	require.Empty(t, report.Skip)

	after, err := os.ReadFile("/sys/fs/cgroup/cgroup.subtree_control")
	require.NoError(t, err)
	require.Equal(t, before, after, "discovery must not enable or disable controllers")
}
