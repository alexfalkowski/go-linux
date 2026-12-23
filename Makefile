profile ?= rootless
required ?= true
delegation ?=

export GO_LINUX_TEST_PROFILE := $(profile)
export GO_LINUX_TEST_REQUIRED := $(required)
export GO_LINUX_TEST_ARCH := $(arch)
export GO_LINUX_TEST_CGROUP := $(delegation)
export GO_LINUX_TEST_CGROUP_IO_DEVICE := $(value io-device)
export GO_LINUX_TEST_CGROUP_IO_STORAGE := $(value io-storage)
export GO_LINUX_TEST_CGROUP_HUGETLB_POOL := $(value hugetlb-pool)
export GO_LINUX_TEST_CGROUP_RDMA_DEVICE := $(value rdma-device)
export GO_LINUX_TEST_CGROUP_RDMA_RXE := $(value rdma-rxe)
export GO_LINUX_TEST_CGROUP_MISC_SEV := $(value misc-sev)
export GO_LINUX_TEST_CGROUP_DMEM_FIXTURE := $(value dmem-fixture)
export GO_LINUX_TEST_WRITE_ZEROES := $(value write-zeroes)

include bin/build/make/help.mak
include bin/build/make/go.mak
include bin/build/make/git.mak
include bin/build/make/claude.mak
include bin/build/make/codex.mak

# Run the shared harness without test-result caching and retain every test event.
specs: override export GOFLAGS := -count=1 $(GOFLAGS)
specs: export GOTESTSUM_JSONFILE := test/reports/specs.json

# Require passing events for the named tests in the latest specs report (package and tests required).
check-specs: export tests := $(value tests)
check-specs:
	@scripts/ci/check-specs "$(MODULE)/$$package" "$$tests"

# Report Linux prerequisites as JSON; profile=namespaces selects isolation checks.
test-environment:
	@go run -mod=vendor ./internal/cmd/testenv

# Record prerequisites and run required rootless quality checks, tests, and coverage (package optional).
verify-rootless: dep
	@bash -eo pipefail -c '$(MAKE) test-environment profile=rootless required=true | tee test/reports/environment.json'
	@$(MAKE) lint scripts-lint sec vet
	@$(MAKE) specs profile=rootless required=true
	@$(MAKE) coverage

# Run rootless verification in a nonroot Docker container with the pinned syscall profile (image, arch required).
verify-rootless-container: export image := $(value image)
verify-rootless-container:
	@scripts/rootless "$$image" "$$GO_LINUX_TEST_ARCH"

# Upload coverage from a nonroot Docker container using the Go image (image required).
codecov-upload-container: export image := $(value image)
codecov-upload-container:
	@scripts/coverage "$$image"

# Stage the raw CI coverage profile in its facility/architecture workspace partition.
coverage-workspace-stage: export partition := $(value partition)
coverage-workspace-stage:
	@scripts/coverage-workspace stage "$$partition"

# Merge all required CI workspace profiles into profile.cov before running coverage.
coverage-workspace-merge:
	@scripts/coverage-workspace merge

# Record prerequisites and run the required isolated Netlink suites.
verify-netlink:
	@bash -eo pipefail -c '$(MAKE) test-environment profile=namespaces required=true | tee test/reports/environment.json'
	@$(MAKE) specs package= PACKAGES="$(MODULE)/netlink $(MODULE)/netlink/route $(MODULE)/netlink/sockdiag $(MODULE)/uevent" profile=namespaces required=true

# Run required Netlink verification in privileged Docker (image and native arch required).
verify-netlink-container: export image := $(value image)
verify-netlink-container:
	@scripts/netlink "$$image" "$$GO_LINUX_TEST_ARCH"

# Record prerequisites and run required namespace, process supervision, device-metadata, pidfd, PTY, capability, and security scenarios.
verify-namespace:
	@bash -eo pipefail -c '$(MAKE) test-environment profile=namespaces required=true | tee test/reports/environment.json'
	@$(MAKE) specs package= PACKAGES="$(MODULE)/namespace $(MODULE)/file $(MODULE)/capability $(MODULE)/seccomp $(MODULE)/landlock $(MODULE)/pidfd $(MODULE)/process $(MODULE)/pty $(MODULE)/internal/testenv" profile=namespaces required=true

# Run namespace, capability, and security privilege verification in privileged Docker (image and native arch required).
verify-namespace-container: export image := $(value image)
verify-namespace-container:
	@scripts/namespace "$$image" "$$GO_LINUX_TEST_ARCH"

# Record prerequisites and run required seccomp supervisor and target scenarios.
verify-seccomp-notify: dep
	@bash -eo pipefail -c '$(MAKE) --no-print-directory test-environment profile=seccomp-notify required=true | tee test/reports/environment.json'
	@$(MAKE) specs package=seccomp profile=seccomp-notify required=true

# Run seccomp notification verification in a nonroot Docker container (image and native arch required).
verify-seccomp-notify-container: export image := $(value image)
verify-seccomp-notify-container:
	@scripts/rootless "$$image" "$$GO_LINUX_TEST_ARCH" seccomp-notify

# Run required cgroup tests (delegation, optional io-device, hugetlb-pool=true, rdma-device, misc-sev=true, dmem-fixture=true).
verify-cgroup:
	@bash -eo pipefail -c '$(MAKE) --no-print-directory test-environment profile=cgroup required=true | tee test/reports/environment.json'
	@$(MAKE) specs package=cgroup profile=cgroup required=true

# Run required cgroup verification in Docker (image, arch required; io-storage=true, rdma-rxe=true, dmem-fixture=true on a disposable host).
verify-cgroup-container: export image := $(value image)
verify-cgroup-container:
	@scripts/cgroup "$$image" "$$GO_LINUX_TEST_ARCH"

# Verify cgroup HugeTLB pool accounting on the pinned stable kernel (arch required, accelerator=tcg or kvm).
verify-hugetlb-vm: export accelerator := $(or $(value accelerator),tcg)
verify-hugetlb-vm:
	@scripts/ci/verify-vm hugetlb "$$GO_LINUX_TEST_ARCH" "$$accelerator"

# Verify Landlock pathname socket and UDP rights on the pinned stable kernel (arch required, accelerator=tcg or kvm).
verify-landlock-vm: export accelerator := $(or $(value accelerator),tcg)
verify-landlock-vm:
	@scripts/ci/verify-vm landlock "$$GO_LINUX_TEST_ARCH" "$$accelerator"

# Verify Linux 7.4 operations in a pinned guest (arch required, optional suite=socket, seccomp, mount, route, uring, perf or keyring).
verify-linux74-vm: export accelerator := $(or $(value accelerator),tcg)
verify-linux74-vm: export suite := $(or $(value suite),linux74)
verify-linux74-vm:
	@scripts/ci/verify-vm "$$suite" "$$GO_LINUX_TEST_ARCH" "$$accelerator"

# Verify Taskstats exit accounting and subscription cleanup on the pinned stable kernel (arch required, accelerator=tcg or kvm).
verify-taskstats-vm: export accelerator := $(or $(value accelerator),tcg)
verify-taskstats-vm:
	@scripts/ci/verify-vm taskstats "$$GO_LINUX_TEST_ARCH" "$$accelerator"

# Check the pinned guest kernel against the latest upstream stable release.
check-kernel:
	@scripts/ci/stable-kernel check

# Update the stable kernel pin and both guest image checksums.
update-kernel:
	@scripts/ci/stable-kernel update

# Record prerequisites and run required isolated mount, filesystem, and quota tests.
verify-mount:
	@bash -eo pipefail -c '$(MAKE) test-environment profile=namespaces required=true | tee test/reports/environment.json'
	@$(MAKE) specs package= PACKAGES="$(MODULE)/mount $(MODULE)/quota" profile=namespaces required=true
	@$(MAKE) check-specs package=mount tests="TestOverlayDeviceWhiteoutHidesOnlyTheSelectedName TestOverlayXattrWhiteoutHidesOnlyTheSelectedName"
	@$(MAKE) check-specs package=mount tests="TestEnableVerityProtectsFileAndPersistsDigest TestMeasureVerityReadsSHA512Digest TestVerityPreservesUnsupportedFilesystemErrors"
	@$(MAKE) check-specs package=quota tests="TestProjectUsageTracksOpenUnlinkedFileOnExt4 TestProjectUsagePreservesDisabledAccountingError"

# Run required mount verification in privileged Docker (image and arch required). Select write-zeroes=true on a disposable host.
verify-mount-container: export image := $(value image)
verify-mount-container:
	@scripts/mount "$$image" "$$GO_LINUX_TEST_ARCH"

# Record prerequisites and run required isolated descriptor/permission fanotify tests (arch optional).
verify-fanotify:
	@bash -eo pipefail -c '$(MAKE) test-environment profile=namespaces required=true | tee test/reports/environment.json'
	@$(MAKE) specs package=fanotify profile=namespaces required=true

# Run fanotify verification in privileged Docker (image and arch required).
verify-fanotify-container: export image := $(value image)
verify-fanotify-container:
	@scripts/fanotify "$$image" "$$GO_LINUX_TEST_ARCH"

# Record prerequisites and run required real-time scheduling tests on a disposable runner.
verify-sched:
	@bash -eo pipefail -c '$(MAKE) --no-print-directory test-environment profile=sched required=true | tee test/reports/environment.json'
	@$(MAKE) specs package=sched profile=sched required=true

# Run required scheduling verification in rootful Docker (image and native arch required).
verify-sched-container: export image := $(value image)
verify-sched-container:
	@scripts/sched "$$image" "$$GO_LINUX_TEST_ARCH"

# Record prerequisites and run required hard-limit raise tests on a disposable runner.
verify-rlimit:
	@bash -eo pipefail -c '$(MAKE) --no-print-directory test-environment profile=rlimit required=true | tee test/reports/environment.json'
	@$(MAKE) specs package=rlimit profile=rlimit required=true

# Run required resource-limit verification in rootful Docker (image and native arch required).
verify-rlimit-container: export image := $(value image)
verify-rlimit-container:
	@scripts/rlimit "$$image" "$$GO_LINUX_TEST_ARCH"

# Record prerequisites and run required asynchronous file I/O tests.
verify-uring:
	@bash -eo pipefail -c '$(MAKE) --no-print-directory test-environment profile=uring required=true | tee test/reports/environment.json'
	@$(MAKE) specs package= PACKAGES="$(MODULE)/uring $(MODULE)/internal/testenv" profile=uring required=true

# Run required io_uring verification in a nonroot Docker container (image and native arch required).
verify-uring-container: export image := $(value image)
verify-uring-container:
	@scripts/rootless "$$image" "$$GO_LINUX_TEST_ARCH" uring

# Record prerequisites and run required software counter, group, and sampling tests.
verify-perf:
	@bash -eo pipefail -c '$(MAKE) --no-print-directory test-environment profile=perf required=true | tee test/reports/environment.json'
	@$(MAKE) specs package= PACKAGES="$(MODULE)/perf $(MODULE)/internal/testenv" profile=perf required=true

# Run required perf verification in Docker (image and native arch required).
verify-perf-container: export image := $(value image)
verify-perf-container:
	@scripts/perf "$$image" "$$GO_LINUX_TEST_ARCH"

# Record prerequisites and run required user-mode fault resolution and mapping event tests.
verify-userfaultfd:
	@bash -eo pipefail -c '$(MAKE) --no-print-directory test-environment profile=userfaultfd required=true | tee test/reports/environment.json'
	@$(MAKE) specs package= PACKAGES="$(MODULE)/userfaultfd $(MODULE)/internal/testenv" \
		COVER_PACKAGES="$(MODULE)/userfaultfd,$(MODULE)/internal/testenv,$(MODULE)/mmap,$(MODULE)/internal/mapping" profile=userfaultfd required=true

# Run required userfaultfd verification in a nonroot Docker container (image and native arch required).
verify-userfaultfd-container: export image := $(value image)
verify-userfaultfd-container:
	@scripts/rootless "$$image" "$$GO_LINUX_TEST_ARCH" userfaultfd

# Record prerequisites and run required userfaultfd fork event tests.
verify-userfaultfd-fork:
	@bash -eo pipefail -c '$(MAKE) --no-print-directory test-environment profile=userfaultfd-fork required=true | tee test/reports/environment.json'
	@$(MAKE) specs package=userfaultfd profile=userfaultfd-fork required=true

# Verify fork events in rootful Docker with CAP_SYS_PTRACE (image and native arch required).
verify-userfaultfd-fork-container: export image := $(value image)
verify-userfaultfd-fork-container:
	@scripts/rootless "$$image" "$$GO_LINUX_TEST_ARCH" userfaultfd-fork

# Run the keyring suite (profile=request-key includes construction on the disposable VM).
verify-keyring: override profile := $(if $(filter request-key,$(profile)),request-key,keyring)
verify-keyring:
	@bash -eo pipefail -c '$(MAKE) --no-print-directory test-environment profile=$(profile) required=true | tee test/reports/environment.json'
	@$(MAKE) specs package= PACKAGES="$(MODULE)/keyring $(MODULE)/internal/testenv" profile=$(profile) required=true

# Verify keyrings with a remapped test UID (set disposable-vm=true for unremapped Docker on a disposable VM).
verify-keyring-container: export image := $(value image)
verify-keyring-container: export GO_LINUX_TEST_DISPOSABLE_VM := $(value disposable-vm)
verify-keyring-container:
	@scripts/keyring "$$image" "$$GO_LINUX_TEST_ARCH"

# Check that the keyring launcher rejects an unremapped UID on rootful Docker (image required).
verify-keyring-isolation: export image := $(value image)
verify-keyring-isolation:
	@scripts/keyring-isolation "$$image"

# Record prerequisites and run the required private IPC namespace suites.
verify-ipc:
	@bash -eo pipefail -c '$(MAKE) --no-print-directory test-environment profile=ipc required=true | tee test/reports/environment.json'
	@$(MAKE) specs package= PACKAGES="$(MODULE)/mqueue $(MODULE)/sysvipc $(MODULE)/internal/testenv" profile=ipc required=true

# Verify IPC in a private Docker IPC namespace (image and native arch required).
verify-ipc-container: export image := $(value image)
verify-ipc-container:
	@scripts/ipc "$$image" "$$GO_LINUX_TEST_ARCH"

# Run clock-changing timerfd tests only on a disposable VM (set clock_change=true).
verify-timerfd: export GO_LINUX_TEST_CLOCK_CHANGE := $(clock_change)
verify-timerfd: override export GOFLAGS := $(GOFLAGS) -tags=clockchange
verify-timerfd:
	@test "$$GO_LINUX_TEST_CLOCK_CHANGE" = true || { printf '%s\n' 'clock-changing tests require clock_change=true on a disposable VM' >&2; exit 2; }
	@bash -eo pipefail -c '$(MAKE) test-environment GOFLAGS="$$GOFLAGS" | tee test/reports/environment.json'
	@$(MAKE) vet GOFLAGS="$$GOFLAGS"
	@$(MAKE) specs package=timerfd profile=rootless required=true GOFLAGS="$$GOFLAGS"

# Run timerfd clock changes in privileged Docker on a disposable VM (image, arch, clock_change=true required).
verify-timerfd-container: export image := $(value image)
verify-timerfd-container: export GO_LINUX_TEST_CLOCK_CHANGE := $(clock_change)
verify-timerfd-container:
	@scripts/timerfd "$$image" "$$GO_LINUX_TEST_ARCH"

# Run go vet over the module, including test code.
vet:
	@go vet -mod=vendor ./...

# Check repository-owned Bash scripts with ShellCheck.
scripts-lint:
	@shellcheck -x scripts/ci/* scripts/coverage scripts/coverage-workspace scripts/rootless scripts/keyring-isolation scripts/keyring scripts/ipc scripts/netlink scripts/namespace scripts/cgroup scripts/mount scripts/timerfd scripts/fanotify scripts/sched scripts/rlimit scripts/perf scripts/container.sh

# Validate CircleCI configuration with the official CLI (requires CircleCI API access).
ci-validate:
	@circleci config validate .circleci/config.yml
