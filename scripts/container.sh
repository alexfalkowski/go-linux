#!/usr/bin/env bash
# Shared Docker setup for repository verification and coverage launchers.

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
  local docker_options=()
  shift

  while [[ $1 != -- ]]; do
    docker_options+=("$1")
    shift
  done
  shift

  docker run --quiet --rm --privileged --user root \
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

# Run inside the launcher's private cgroup namespace to keep the delegation
# isolated. The runner leaf keeps both domain parents free of internal tasks.
verify_cgroup_delegation() {
  local arch=$1 kernel=$2 io_device=$3
  local cgroup_root=/sys/fs/cgroup
  local runner=$cgroup_root/runner delegation=$cgroup_root/delegation
  local controller_updates=(+cpu +cpuset +hugetlb +io +memory +pids)
  local controllers update controller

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

  prepare_verification_checkout
  exec make verify-cgroup delegation="$delegation" arch="$arch" kernel="$kernel" io-device="$io_device"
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

  docker run --quiet --rm --init --user root \
    --cap-drop ALL --cap-add CHOWN --cap-add DAC_OVERRIDE --cap-add FOWNER \
    --cap-add SETUID --cap-add SETGID --cap-add SETPCAP --cap-add KILL \
    --security-opt no-new-privileges \
    --mount "type=bind,src=$PWD,dst=/work" --workdir /work \
    --env HOME=/home/circleci \
    "${docker_options[@]}" \
    -- "$image" bash -eo pipefail -c '
      # Remap only the image home, outside /work, preserving checkout ownership.
      usermod --uid "$1" circleci
      uid=$1
      gid=$2
      shift 2
      exec setpriv --reuid="$uid" --regid="$gid" --clear-groups \
        --inh-caps=-all --ambient-caps=-all --bounding-set=-all \
        "$@"
    ' "$label" "$(id -u)" "$(id -g)" "$@"
}
