#!/usr/bin/env bash
# Shared Docker setup for repository verification and coverage launchers.

# Run Docker with the runner kernel selection and CircleCI verification caches.
# Pass the workload label followed by the remaining docker run arguments.
run_container() {
  local label=$1
  local cache_options=()
  shift

  if [[ ${CIRCLECI:-} == true && $label != coverage ]]; then
    local cache="$HOME/.cache/go-linux"
    mkdir -p "$cache"
    cache_options=(--mount "type=bind,src=$cache,dst=/go-cache"
      --env GOCACHE=/go-cache/build --env GOMODCACHE=/go-cache/mod)
  fi

  docker run --quiet --rm --user root --env GO_LINUX_TEST_RUNNER_KERNEL \
    "${cache_options[@]}" "$@"
}

# Run a facility's verification in privileged Docker after dependency setup.
# Arguments after the facility are its architecture and Make assignments.
run_privileged_container() {
  local image=$1
  local facility=$2
  shift 2

  run_privileged_container_command "$image" -- verify_facility "$facility" "$@"
}

# After the image, pass extra Docker options, --, then a verification function
# defined in this file and its arguments.
run_privileged_container_command() {
  local image=$1
  shift

  run_verification_container "$image" --privileged "$@"
}

# Run a verification function as root. After the image, pass Docker options,
# --, then the function and its arguments.
run_verification_container() {
  local image=$1
  local docker_options=()
  shift

  while [[ $1 != -- ]]; do
    docker_options+=("$1")
    shift
  done
  shift

  run_container verification \
    "${docker_options[@]}" \
    --mount "type=bind,src=$PWD,dst=/home/circleci/go-linux" \
    --workdir /home/circleci/go-linux \
    -- "$image" bash -eo pipefail -c '
      source scripts/container.sh
      "$@"
    ' verification "$@"
}

# Run a standard facility target from inside its privileged container.
verify_facility() {
  local facility=$1 arch=$2
  shift 2

  if [[ $facility == mount ]] && ! command -v btrfs >/dev/null; then
    apt-get -qq update
    DEBIAN_FRONTEND=noninteractive apt-get -qq install -y --no-install-recommends btrfs-progs
  fi
  prepare_verification_checkout
  make "verify-$facility" arch="$arch" "$@"
}

# Trust the mounted checkout under the container user and refresh dependencies.
prepare_verification_checkout() {
  git config --global --add safe.directory /home/circleci/go-linux
  make dep
}

# Load one disposable SCSI disk. Extra arguments configure its kernel fixture.
# The exit trap unloads only a module this launcher successfully loaded.
load_disposable_scsi_disk() {
  scsi_disk_privilege=()
  if (( EUID != 0 )); then
    scsi_disk_privilege=(sudo -n)
  fi

  "${scsi_disk_privilege[@]}" modprobe --first-time scsi_debug \
    add_host=1 max_luns=1 num_tgts=1 dev_size_mb=64 "$@"
  trap '"${scsi_disk_privilege[@]}" modprobe --remove --first-time scsi_debug' EXIT
}

# Build the provider for the running kernel and keep it loaded for one command.
# Separate exit traps release only this invocation's module and build directory.
with_cgroup_dmem_fixture() (
  set -eo pipefail
  local build privilege=()
  if (( EUID != 0 )); then
    privilege=(sudo -n)
  fi
  build=$(mktemp -d)
  trap 'rm -rf -- "$build"' EXIT
  cp test/fixtures/dmem/{Kbuild,go_linux_dmem.c} "$build/"
  make -C "/lib/modules/$(uname -r)/build" M="$build" modules
  (
    "${privilege[@]}" insmod "$build/go_linux_dmem.ko"
    trap '"${privilege[@]}" rmmod go_linux_dmem' EXIT
    "$@"
  )
)

# Run inside the launcher's private cgroup namespace to keep the delegation
# isolated. The runner leaf keeps both domain parents free of internal tasks.
verify_cgroup_delegation() {
  local arch=$1 io_device=$2 rdma_rxe=$3 dmem_fixture=$4
  local cgroup_root=/sys/fs/cgroup
  local runner=$cgroup_root/runner delegation=$cgroup_root/delegation
  local controller_updates=(+cpu +cpuset +dmem +hugetlb +io +memory +misc +pids)
  local controllers update controller rdma_device=

  if [[ $rdma_rxe == true ]]; then
    controller_updates+=(+rdma)
  fi

  if ! grep -qx "0::/" /proc/self/cgroup; then
    printf 'cgroup verification requires a private v2 namespace rooted at the container\n' >&2
    exit 2
  fi

  # A fresh mount uses the private namespace root.
  mount --make-rprivate /
  mount -t cgroup2 none "$cgroup_root"
  controllers=$(<"$cgroup_root/cgroup.controllers")
  for update in "${controller_updates[@]}"; do
    controller=${update#+}
    if [[ " $controllers " != *" $controller "* ]]; then
      printf 'cgroup verification requires the %s controller in the container delegation\n' "$controller" >&2
      exit 2
    fi
  done

  mkdir "$runner"
  printf '%s\n' "$$" > "$runner/cgroup.procs"
  printf '%s\n' "${controller_updates[*]}" > "$cgroup_root/cgroup.subtree_control"
  mkdir "$delegation"
  printf '%s\n' "${controller_updates[*]}" > "$delegation/cgroup.subtree_control"

  if [[ $rdma_rxe == true ]]; then
    rdma_device=$(
      set -e
      prepare_cgroup_rdma_device
    )
  fi

  prepare_verification_checkout
  exec make verify-cgroup delegation="$delegation" arch="$arch" io-device="$io_device" rdma-device="$rdma_device" dmem-fixture="$dmem_fixture"
}

# Register Soft-RoCE on an isolated veth pair. Network namespace teardown
# unregisters the veth and its RDMA device, including after a failed run.
prepare_cgroup_rdma_device() {
  local uuid device verbs path numbers

  if ! command -v rdma >/dev/null || ! command -v ip >/dev/null; then
    apt-get -qq update >&2
    DEBIAN_FRONTEND=noninteractive apt-get -qq install -y --no-install-recommends iproute2 >&2
  fi
  ip link add golinux-rdma0 type veth peer name golinux-rdma1
  ip link set golinux-rdma0 up
  ip link set golinux-rdma1 up
  # The cgroup controller lists RDMA devices across network namespaces.
  read -r uuid < /proc/sys/kernel/random/uuid
  uuid=${uuid//-/}
  device="rxe${uuid:0:12}"
  rdma link add "$device" type rxe netdev golinux-rdma0

  for verbs in /sys/class/infiniband_verbs/uverbs*; do
    if [[ ! -r $verbs/ibdev || $(<"$verbs/ibdev") != "$device" ]]; then
      continue
    fi
    path="/dev/infiniband/${verbs##*/}"
    if [[ ! -c $path ]]; then
      # Docker's /dev may have been populated before the uverbs node existed.
      numbers=$(<"$verbs/dev")
      if [[ ! $numbers =~ ^[0-9]+:[0-9]+$ ]]; then
        printf 'The Soft-RoCE uverbs device has an invalid device number\n' >&2
        return 2
      fi
      mkdir -p /dev/infiniband
      mknod "$path" c "${numbers%:*}" "${numbers#*:}"
    fi
    printf '%s\n' "$path"
    return
  done

  printf 'The Soft-RoCE uverbs device did not appear\n' >&2
  return 2
}

# Run a command as the checkout owner with empty capability sets. After image
# and label, pass extra Docker options, --, then the command and its arguments.
# Keep a root init for cross-UID permission checks and signal forwarding; only
# the setup process receives the capabilities needed to remap/drop identity.
run_nonroot_container() {
  local image=$1
  local label=$2
  local docker_options=()
  shift 2

  while [[ $1 != -- ]]; do
    docker_options+=("$1")
    shift
  done
  shift

  # Expand the UID and fixture arguments in the container's shell.
  # shellcheck disable=SC2016
  run_container "$label" --init \
    --cap-drop ALL --cap-add CHOWN --cap-add DAC_OVERRIDE --cap-add FOWNER \
    --cap-add SETUID --cap-add SETGID --cap-add SETPCAP --cap-add KILL \
    --security-opt no-new-privileges \
    --mount "type=bind,src=$PWD,dst=/work" --workdir /work \
    --env HOME=/home/circleci \
    "${docker_options[@]}" \
    -- "$image" bash -eo pipefail -c '
      uid=$1
      gid=$2
      shift 2
      if [[ $0 == keyring && ${GO_LINUX_TEST_DISPOSABLE_VM:-} != true ]]; then
        # Check the UID map of this launch, even if the selected Docker daemon changed.
        mapped_uid=
        while read -r inside outside length; do
          if (( uid >= inside && uid - inside < length )); then
            mapped_uid=$((outside + uid - inside))
            break
          fi
        done < /proc/self/uid_map
        if [[ -z $mapped_uid || $mapped_uid == "$uid" || $mapped_uid == 0 ]]; then
          echo "keyring verification requires the test UID to map to a different, nonroot host UID; use disposable-vm=true only on a disposable VM" >&2
          exit 2
        fi
      fi
      # Remap only the image home, outside /work, preserving checkout ownership.
      usermod --uid "$uid" circleci
      exec setpriv --reuid="$uid" --regid="$gid" --clear-groups \
        --inh-caps=-all --ambient-caps=-all --bounding-set=-all \
        "$@"
    ' "$label" "$(id -u)" "$(id -g)" "$@"
}
