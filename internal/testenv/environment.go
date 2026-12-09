//go:build linux

package testenv

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/alexfalkowski/go-linux/v7/capability"
	"github.com/alexfalkowski/go-linux/v7/cgroup"
	"github.com/alexfalkowski/go-linux/v7/seccomp"
	"github.com/alexfalkowski/go-linux/v7/userfaultfd"
	"golang.org/x/sys/unix"
)

// Check observes the host and probes the selected profile's prerequisites.
// The namespace probe runs in a bounded subprocess. Check never changes the
// calling process's namespaces, cgroup, or host policy. Known unavailable
// prerequisites can be recorded in Skip for optional runs. Unexpected errors
// and runner identity mismatches always fail. Cgroup discovery checks readable
// identity and controller files. Live tests verify mutation permissions.
func Check(options Options) (Report, error) {
	options, err := normalize(options)
	if err != nil {
		return Report{}, err
	}

	report, err := inspect()
	if err != nil {
		return report, err
	}

	report.Profile = options.Profile
	if err := checkRunner(report, options); err != nil {
		return report, err
	}

	return checkProfile(report, options)
}

// OpenRDMADevice pins the selected uverbs node and resolves its controller name
// through sysfs. The caller owns the O_PATH file. Acquisition opens no context.
func OpenRDMADevice(path string) (*os.File, cgroup.RDMADevice, error) {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, "", &os.PathError{Op: "open", Path: path, Err: err}
	}

	name, err := rdmaDeviceName(fd)
	if err != nil {
		return nil, "", errors.Join(err, unix.Close(fd))
	}

	return os.NewFile(uintptr(fd), path), name, nil
}

// PrerequisitePolicy controls unavailable prerequisites for selected coverage.
type PrerequisitePolicy uint8

// SkipUnavailable permits a skip when a known prerequisite is unavailable.
const SkipUnavailable PrerequisitePolicy = 0

// FailUnavailable requires all selected prerequisites.
const FailUnavailable PrerequisitePolicy = 1

// KernelPolicy selects which kernel a verification run covers.
type KernelPolicy uint8

// ObserveHostKernel records the running kernel for host facility checks.
const ObserveHostKernel KernelPolicy = 0

// RequirePinnedKernel requires the upstream stable patch selected by the repository.
const RequirePinnedKernel KernelPolicy = 1

// HugeTLBCoverage selects which HugeTLB accounting scenarios to run.
type HugeTLBCoverage uint8

// SkipPoolAccounting runs only scenarios that work with an empty pool.
const SkipPoolAccounting HugeTLBCoverage = 0

// IncludePoolAccounting also exercises reservation and fault accounting with a preprovisioned page.
const IncludePoolAccounting HugeTLBCoverage = 1

// MiscCoverage selects which miscellaneous resource scenarios to run.
type MiscCoverage uint8

// SkipSEVAccounting runs only scenarios that do not allocate SEV resources.
const SkipSEVAccounting MiscCoverage = 0

// IncludeSEVAccounting also exercises misc enforcement with real AMD SEV ASIDs.
const IncludeSEVAccounting MiscCoverage = 1

// DmemCoverage selects whether to charge a test-provider region.
type DmemCoverage uint8

// SkipDmemFixture leaves the configured region scenario unselected.
const SkipDmemFixture DmemCoverage = 0

// IncludeDmemFixture exercises charge accounting in a disposable VM.
const IncludeDmemFixture DmemCoverage = 1

// FromEnvironment reads only the documented GO_LINUX_TEST settings. It
// requires selected prerequisites by default and validates settings without
// echoing unrecognized inherited values into diagnostics.
func FromEnvironment() (Options, error) {
	options := Options{
		Profile:          os.Getenv("GO_LINUX_TEST_PROFILE"),
		Architecture:     os.Getenv("GO_LINUX_TEST_ARCH"),
		Delegation:       os.Getenv("GO_LINUX_TEST_CGROUP"),
		CgroupIODevice:   os.Getenv("GO_LINUX_TEST_CGROUP_IO_DEVICE"),
		CgroupRDMADevice: os.Getenv("GO_LINUX_TEST_CGROUP_RDMA_DEVICE"),
		Prerequisites:    FailUnavailable,
	}
	switch os.Getenv("GO_LINUX_TEST_RUNNER_KERNEL") {
	case "", "pinned":
		options.Kernel = RequirePinnedKernel
	case "host":
		options.Kernel = ObserveHostKernel
	default:
		return Options{}, errors.New("GO_LINUX_TEST_RUNNER_KERNEL must be pinned or host")
	}
	if value := os.Getenv("GO_LINUX_TEST_REQUIRED"); value != "" {
		required, err := strconv.ParseBool(value)
		if err != nil {
			return Options{}, errors.New("GO_LINUX_TEST_REQUIRED must be a boolean")
		}
		if !required {
			options.Prerequisites = SkipUnavailable
		}
	}
	if err := options.readCgroupCoverage(); err != nil {
		return Options{}, err
	}

	return normalize(options)
}

// Options selects verification coverage and optional runner identity checks.
type Options struct {
	// UserfaultFDFeatures selects the features needed by an optional userfaultfd
	// test. A nil mask or a required run probes the full suite.
	UserfaultFDFeatures *userfaultfd.Features

	// Profile selects rootless (the default), namespaces, cgroup, seccomp-notify,
	// sched, rlimit, uring, perf, userfaultfd, userfaultfd-fork, keyring, request-key,
	// or ipc coverage.
	Profile string

	// Delegation is an explicitly supplied cgroup v2 subtree for live tests.
	// Empty means no delegation is selected; discovery never changes the subtree.
	Delegation string

	// CgroupIODevice selects a disposable block device for direct-read testing.
	// Empty leaves storage-backed coverage unselected.
	CgroupIODevice string

	// CgroupRDMADevice selects a disposable Soft-RoCE uverbs character device.
	// Empty leaves live RDMA coverage unselected.
	CgroupRDMADevice string

	// Architecture optionally requires both Go and uname to match amd64 or arm64.
	Architecture string

	// Kernel selects host observation or exact pinned-patch verification.
	Kernel KernelPolicy

	// Prerequisites selects how missing prerequisites are handled. Zero permits skips.
	Prerequisites PrerequisitePolicy

	// HugeTLBCoverage selects pool-backed accounting for the cgroup profile.
	// The zero value skips tests that consume a huge page.
	HugeTLBCoverage HugeTLBCoverage

	// MiscCoverage selects AMD SEV accounting for the cgroup profile.
	MiscCoverage MiscCoverage

	// DmemCoverage selects the test provider for device-memory accounting.
	DmemCoverage DmemCoverage

	// IOUringCoverage selects the operations the uring profile probes.
	// The default includes ordinary I/O, fixed I/O, and cancellation.
	IOUringCoverage IOUringCoverage
}

// Required reports whether unavailable selected prerequisites must fail.
func (options Options) Required() bool {
	return options.Prerequisites == FailUnavailable
}

func (options *Options) readCgroupCoverage() error {
	switch os.Getenv("GO_LINUX_TEST_CGROUP_HUGETLB_POOL") {
	case "", "false":
		options.HugeTLBCoverage = SkipPoolAccounting
	case "true":
		options.HugeTLBCoverage = IncludePoolAccounting
	default:
		return errors.New("hugetlb-pool must be true or false")
	}
	switch os.Getenv("GO_LINUX_TEST_CGROUP_MISC_SEV") {
	case "", "false":
		options.MiscCoverage = SkipSEVAccounting
	case "true":
		options.MiscCoverage = IncludeSEVAccounting
	default:
		return errors.New("misc-sev must be true or false")
	}
	switch os.Getenv("GO_LINUX_TEST_CGROUP_DMEM_FIXTURE") {
	case "", "false":
		options.DmemCoverage = SkipDmemFixture
	case "true":
		options.DmemCoverage = IncludeDmemFixture
	default:
		return errors.New("dmem-fixture must be true or false")
	}
	return nil
}

// Report records runner observations, including a namespace creation probe.
type Report struct {
	// Status contains CapEff, CapBnd, NoNewPrivs, and Seccomp from procfs.
	Status map[string]string `json:"status"`

	// Namespaces maps user, mnt, net, and pid to procfs identifiers or read errors.
	Namespaces map[string]string `json:"namespaces"`

	// Filesystems maps selected mount points to their filesystem type and options.
	Filesystems map[string]string `json:"filesystems"`

	// Controllers records cgroup v2 controller and subtree-control observations.
	Controllers map[string]string `json:"controllers"`

	// CgroupIODevice identifies the selected disposable block device, if any.
	CgroupIODevice string `json:"cgroup_io_device,omitempty"`

	// CgroupRDMADevice records the selected uverbs device path, if any.
	CgroupRDMADevice string `json:"cgroup_rdma_device,omitempty"`

	// CgroupRDMAName records the fixture's kernel device name in RDMA records.
	CgroupRDMAName cgroup.RDMADevice `json:"cgroup_rdma_name,omitempty"`

	// Go is the executing Go runtime version.
	Go string `json:"go"`

	// Kernel is the running kernel release read from procfs.
	Kernel string `json:"kernel"`

	// Machine is the architecture reported by uname -m.
	Machine string `json:"machine"`

	// Architecture is the executing binary's runtime.GOARCH.
	Architecture string `json:"architecture"`

	// Profile is the normalized coverage selection used for this check.
	Profile string `json:"profile"`

	// NamespaceProbe is not-run, available, unavailable, or error.
	NamespaceProbe string `json:"namespace_probe"`

	// NamespaceError retains a failed creation/mapping probe's error, if any.
	NamespaceError string `json:"namespace_error,omitempty"`

	// SeccompNotifyProbe reports discovery of SECCOMP_RET_USER_NOTIF when selected.
	SeccompNotifyProbe string `json:"seccomp_notify_probe,omitempty"`

	// IOUringProbe records the result of the selected io_uring operations.
	IOUringProbe string `json:"io_uring_probe,omitempty"`

	// IOUringDisabled records the observed kernel.io_uring_disabled value, when readable.
	IOUringDisabled string `json:"io_uring_disabled,omitempty"`

	// PerfProbe records the result of software counter, group, and sampler operations.
	PerfProbe string `json:"perf_probe,omitempty"`

	// PerfEventParanoid records the observed kernel.perf_event_paranoid value, when readable.
	PerfEventParanoid string `json:"perf_event_paranoid,omitempty"`

	// UserfaultFDProbe records user-mode registration or authorization to enable fork events.
	UserfaultFDProbe string `json:"userfaultfd_probe,omitempty"`

	// KeyringProbe records the result of operations on a private session ring.
	KeyringProbe string `json:"keyring_probe,omitempty"`

	// RequestKey records whether the controlled fixture is available.
	RequestKey string `json:"request_key,omitempty"`

	// Skip explains an unavailable optional selected profile; otherwise it is empty.
	Skip string `json:"skip,omitempty"`

	// UID is the executing process's real user ID.
	UID int `json:"uid"`

	// CgroupMiscSEVCapacity records the configured ASID capacity when selected.
	CgroupMiscSEVCapacity uint64 `json:"cgroup_misc_sev_capacity,omitempty"`

	// CgroupDmemCapacity records the configured test region capacity in bytes.
	CgroupDmemCapacity uint64 `json:"cgroup_dmem_capacity,omitempty"`

	// CgroupHugeTLBPool records selection of the preprovisioned pool fixture.
	CgroupHugeTLBPool bool `json:"cgroup_hugetlb_pool,omitempty"`
}

func checkProfile(report Report, options Options) (Report, error) {
	switch options.Profile {
	case "cgroup":
		return checkDelegation(report, options)
	case "seccomp-notify":
		return checkSeccompNotify(report, options)
	case "sched":
		return checkInitialUserCapability(report, options, capability.SysNice, "CAP_SYS_NICE")
	case "rlimit":
		return checkInitialUserCapability(report, options, capability.SysResource, "CAP_SYS_RESOURCE")
	case "uring":
		return checkIOUring(report, options)
	case "perf":
		return checkPerf(report, options)
	case "userfaultfd", "userfaultfd-fork":
		return checkUserfaultFD(report, options)
	case "keyring", "request-key":
		return checkKeyring(report, options)
	default:
		return checkNamespaces(report, options)
	}
}

func checkNamespaces(report Report, options Options) (Report, error) {
	if options.Profile == "ipc" {
		return checkIPCNamespace(report, options)
	}

	err := probeNamespaces()
	if err != nil {
		report.NamespaceProbe = "error"
		report.NamespaceError = err.Error()
		// These errors describe the exact clone/mapping prerequisite attempted here,
		// not arbitrary failures from a facility operation under test.
		if !namespaceUnavailable(err) {
			return report, fmt.Errorf("namespace prerequisite probe: %w", err)
		}

		report.NamespaceProbe = "unavailable"
		if options.Profile == "rootless" {
			return report, nil
		}

		reason := fmt.Sprintf("profile=namespaces operation=clone(user,mount,network)+uid/gid-mapping: %v; "+
			"prerequisite=permitted user namespaces, mappings, and namespace quota", err)
		if options.Required() {
			return report, fmt.Errorf("required %s: %w", reason, err)
		}

		report.Skip = reason
	} else {
		report.NamespaceProbe = "available"
	}

	return report, nil
}

func normalize(options Options) (Options, error) {
	if options.Profile == "" {
		options.Profile = "rootless"
	}
	switch options.Profile {
	case "rootless", "namespaces", "cgroup", "seccomp-notify", "sched", "rlimit", "uring", "perf", "userfaultfd", "userfaultfd-fork", "keyring", "request-key", "ipc":
	default:
		return Options{}, errors.New("profile must be rootless, namespaces, cgroup, seccomp-notify, sched, rlimit, uring, " +
			"perf, userfaultfd, userfaultfd-fork, keyring, request-key, or ipc")
	}
	switch options.Architecture {
	case "", "amd64", "arm64":
	default:
		return Options{}, errors.New("architecture must be amd64 or arm64")
	}
	if options.Prerequisites > FailUnavailable {
		return Options{}, errors.New("invalid prerequisite policy")
	}
	if options.Kernel > RequirePinnedKernel {
		return Options{}, errors.New("invalid kernel policy")
	}

	return options, checkCgroupOptions(options)
}

func checkCgroupOptions(options Options) error {
	if options.Delegation != "" && !filepath.IsAbs(options.Delegation) {
		return errors.New("delegation must be an absolute cgroup v2 path")
	}
	if options.CgroupIODevice != "" && !filepath.IsAbs(options.CgroupIODevice) {
		return errors.New("io-device must be an absolute disposable block device path")
	}
	if options.CgroupRDMADevice != "" && !filepath.IsAbs(options.CgroupRDMADevice) {
		return errors.New("rdma-device must be an absolute uverbs character device path")
	}
	if options.HugeTLBCoverage > IncludePoolAccounting {
		return errors.New("invalid HugeTLB coverage")
	}
	if options.MiscCoverage > IncludeSEVAccounting {
		return errors.New("invalid misc coverage")
	}
	if options.DmemCoverage > IncludeDmemFixture {
		return errors.New("invalid device-memory coverage")
	}
	return nil
}

func checkSeccompNotify(report Report, options Options) (Report, error) {
	available, err := seccomp.ActionAvailable(seccomp.Notify)
	if err != nil {
		report.SeccompNotifyProbe = "error"
		return report, err
	}
	if !available {
		const reason = "profile=seccomp-notify requires SECCOMP_RET_USER_NOTIF"
		report.SeccompNotifyProbe = "unavailable"
		if options.Required() {
			return report, errors.New(reason)
		}

		report.Skip = reason
		return report, nil
	}

	report.SeccompNotifyProbe = "available"
	return report, nil
}

func checkInitialUserCapability(report Report, options Options, required capability.Set, name string) (Report, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	sets, err := capability.Current()
	if err != nil {
		return report, err
	}
	if sets.Effective&required != 0 {
		const path = "/proc/thread-self/ns/user"
		var namespace unix.Stat_t
		if err := unix.Stat(path, &namespace); err != nil {
			return report, &os.PathError{Op: "stat", Path: path, Err: err}
		}

		// USER_NS_INIT_INO from Linux 7.0's include/uapi/linux/nsfs.h.
		const initialUserNamespaceInode = 0xEFFFFFFD
		if namespace.Ino == initialUserNamespaceInode {
			return report, nil
		}
	}

	reason := fmt.Sprintf("profile=%s requires effective %s in the initial user namespace", options.Profile, name)
	if options.Required() {
		return report, errors.New(reason)
	}

	report.Skip = reason
	return report, nil
}

func checkDelegation(report Report, options Options) (Report, error) {
	if options.Delegation == "" {
		const reason = "profile=cgroup requires delegation=/absolute/delegated/path"
		if options.Required() {
			return report, errors.New(reason)
		}

		report.Skip = reason
		return report, nil
	}

	group, err := cgroup.Open(options.Delegation)
	if err != nil {
		return report, fmt.Errorf("open explicit cgroup delegation: %w", err)
	}
	defer group.Close()
	controllers, err := group.Controllers()
	if err != nil {
		return report, err
	}

	report.Controllers["delegation/cgroup.controllers"] = fmt.Sprint(controllers)
	subtree, err := group.SubtreeControl()
	if err != nil {
		return report, err
	}

	report.Controllers["delegation/cgroup.subtree_control"] = fmt.Sprint(subtree)
	if options.DmemCoverage == IncludeDmemFixture {
		if !slices.Contains(subtree, cgroup.Dmem) {
			return report, errors.New("dmem-fixture requires dmem enabled for children of the test delegation")
		}

		capacity, err := CheckDmemFixture()
		if err != nil {
			return report, err
		}

		report.CgroupDmemCapacity = capacity
	}
	return checkCgroupFixtures(report, options, subtree)
}

func checkCgroupFixtures(report Report, options Options, subtree []cgroup.Controller) (Report, error) {
	if options.CgroupIODevice != "" {
		if err := checkCgroupIODevice(options.CgroupIODevice); err != nil {
			return report, err
		}

		report.CgroupIODevice = options.CgroupIODevice
	}
	if options.CgroupRDMADevice != "" {
		if !slices.Contains(subtree, cgroup.RDMA) {
			return report, errors.New("rdma-device requires rdma enabled for children of the test delegation")
		}

		device, name, err := OpenRDMADevice(options.CgroupRDMADevice)
		if err != nil {
			return report, err
		}

		if err := device.Close(); err != nil {
			return report, err
		}

		report.CgroupRDMADevice = options.CgroupRDMADevice
		report.CgroupRDMAName = name
	}
	if options.MiscCoverage == IncludeSEVAccounting {
		if !slices.Contains(subtree, cgroup.Misc) {
			return report, errors.New("misc-sev requires misc enabled for children of the test delegation")
		}

		capacity, err := checkMiscSEV()
		if err != nil {
			return report, err
		}

		report.CgroupMiscSEVCapacity = capacity
	}
	report.CgroupHugeTLBPool = options.HugeTLBCoverage == IncludePoolAccounting
	return report, nil
}

func checkMiscSEV() (uint64, error) {
	if runtime.GOARCH != "amd64" {
		return 0, errors.New("misc-sev requires an amd64 host with AMD SEV")
	}

	root, err := cgroup.Open("/sys/fs/cgroup")
	if err != nil {
		return 0, err
	}
	defer root.Close()

	capacity, err := root.MiscCapacity()
	if err != nil {
		return 0, fmt.Errorf("misc-sev requires the visible hierarchy root: %w", err)
	}

	count := capacity[cgroup.MiscSEV]
	if count < 2 {
		return 0, errors.New("misc-sev requires at least two configured SEV ASIDs")
	}

	device, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		return 0, fmt.Errorf("misc-sev requires writable /dev/kvm: %w", err)
	}

	return count, device.Close()
}

func rdmaDeviceName(fd int) (cgroup.RDMADevice, error) {
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return "", fmt.Errorf("stat cgroup RDMA fixture: %w", err)
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFCHR {
		return "", errors.New("cgroup RDMA fixture must be a uverbs character device")
	}

	device := fmt.Sprintf("/sys/dev/char/%d:%d", unix.Major(stat.Rdev), unix.Minor(stat.Rdev))
	subsystem, err := os.Readlink(filepath.Join(device, "subsystem"))
	if err != nil {
		return "", fmt.Errorf("read cgroup RDMA fixture subsystem: %w", err)
	}
	// InfiniBand management devices also have an ibdev attribute.
	if filepath.Base(subsystem) != "infiniband_verbs" {
		return "", errors.New("cgroup RDMA fixture must belong to the infiniband_verbs subsystem")
	}

	name, err := os.ReadFile(filepath.Join(device, "ibdev"))
	if err != nil {
		return "", fmt.Errorf("read cgroup RDMA fixture identity: %w", err)
	}

	return cgroup.RDMADevice(strings.TrimSuffix(string(name), "\n")), nil
}

func checkCgroupIODevice(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat cgroup I/O fixture: %w", err)
	}

	mode := info.Mode()
	if mode&os.ModeDevice == 0 || mode&os.ModeCharDevice != 0 {
		return errors.New("cgroup I/O fixture must be a disposable block device")
	}
	return nil
}

func checkRunner(report Report, options Options) error {
	if options.Kernel == RequirePinnedKernel {
		if err := checkKernel(report.Kernel); err != nil {
			return err
		}
	}
	if options.Architecture == "" {
		return nil
	}

	machines := map[string]string{"arm64": "aarch64", "amd64": "x86_64"}
	if report.Architecture != options.Architecture || report.Machine != machines[options.Architecture] {
		return errors.New("execution architecture does not match the requested runner")
	}

	return nil
}

//go:embed kernel
var kernel string

func checkKernel(release string) error {
	version, _, _ := strings.Cut(kernel, "\n")
	if release == version {
		return nil
	}

	suffix, matches := strings.CutPrefix(release, version)
	distributionSuffix := strings.HasPrefix(suffix, "-") || strings.HasPrefix(suffix, "+")
	if matches && distributionSuffix && !strings.HasPrefix(suffix, "-rc") {
		return nil
	}

	return fmt.Errorf("kernel %s does not match the pinned stable kernel %s", release, version)
}

func inspect() (Report, error) {
	report := Report{
		Go: runtime.Version(), Architecture: runtime.GOARCH, UID: os.Getuid(),
		NamespaceProbe: "not-run",
		Status:         make(map[string]string), Namespaces: make(map[string]string),
		Filesystems: make(map[string]string), Controllers: make(map[string]string),
	}
	data, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return report, err
	}

	report.Kernel = strings.TrimSpace(string(data))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	data, err = exec.CommandContext(ctx, "uname", "-m").Output()
	if err != nil {
		return report, fmt.Errorf("uname: %w", err)
	}

	report.Machine = strings.TrimSpace(string(data))
	data, err = os.ReadFile("/proc/self/status")
	if err != nil {
		return report, err
	}

	for line := range strings.SplitSeq(string(data), "\n") {
		key, value, _ := strings.Cut(line, ":")
		switch key {
		case "CapEff", "CapBnd", "NoNewPrivs", "Seccomp":
			report.Status[key] = strings.TrimSpace(value)
		}
	}
	for _, name := range []string{"user", "mnt", "net", "pid", "ipc"} {
		target, err := os.Readlink("/proc/self/ns/" + name)
		if err != nil {
			target = err.Error()
		}
		report.Namespaces[name] = target
	}
	report.Filesystems, err = inspectMounts()
	if err != nil {
		return report, err
	}

	report.Controllers = inspectControllers()

	return report, nil
}

func inspectMounts() (map[string]string, error) {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}

	mounts := make(map[string]string)
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 {
			continue
		}

		switch fields[4] {
		case "/", "/proc", "/sys", "/sys/fs/cgroup":
			_, filesystem, _ := strings.Cut(line, " - ")
			kind, _, _ := strings.Cut(filesystem, " ")
			mounts[fields[4]] = kind + " " + fields[5]
		}
	}

	return mounts, nil
}

func inspectControllers() map[string]string {
	controllers := make(map[string]string)
	for _, name := range []string{"cgroup.controllers", "cgroup.subtree_control"} {
		data, err := os.ReadFile("/sys/fs/cgroup/" + name)
		if err != nil {
			controllers[name] = err.Error()
			continue
		}

		controllers[name] = strings.TrimSpace(string(data))
	}

	return controllers
}

func namespaceUnavailable(err error) bool {
	return errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) ||
		errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.ENOSPC)
}

func probeNamespaces() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "true")
	command.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS | syscall.CLONE_NEWNET,
		UidMappings: []syscall.SysProcIDMap{{
			ContainerID: 0, HostID: os.Getuid(), Size: 1,
		}},
		GidMappings: []syscall.SysProcIDMap{{
			ContainerID: 0, HostID: os.Getgid(), Size: 1,
		}},
	}

	return command.Run()
}
