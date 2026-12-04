# eBPF loading and cgroup accounting

Use [bpf](../bpf/doc.go) to load application-supplied eBPF ELF objects, read or
change maps, and attach cgroup socket-buffer programs for workload accounting.
Compile trusted programs at build time for the target endianness. The Go
loader accepts an `io.ReaderAt` and runs without a compiler or cgo. Program
relocations may require compatible kernel BTF. Kernel configuration must
provide BPF and cgroup BPF. The calling thread needs privileges for the
object and hook, typically `CAP_BPF` and `CAP_NET_ADMIN` in the initial user
namespace for cgroup network accounting. Runner syscall and security policy
must permit the operations.

## Account for a workload

Open a delegated `cgroup.Group` dedicated to the workload. The object in this
example declares an `outgoing` program in `cgroup_skb/egress` and a `packets`
per-CPU array with native-endian 64-bit packet counts. The program increments
slot 1 and permits the packet. An ingress program attached with
`bpf.Ingress` can count incoming packets in slot 0.

```go
func countSent(group *cgroup.Group, object io.ReaderAt, cmd *exec.Cmd) (uint64, error) {
	collection, err := bpf.Load(object)
	if err != nil {
		return 0, err
	}
	defer collection.Close()

	program, err := collection.Program("outgoing")
	if err != nil {
		return 0, err
	}
	defer program.Close()

	packets, err := collection.Map("packets")
	if err != nil {
		return 0, err
	}
	defer packets.Close()

	link, err := program.AttachCgroup(group, bpf.Egress)
	if err != nil {
		return 0, err
	}
	defer link.Close()

	if err := group.Start(cmd); err != nil {
		return 0, err
	}
	if err := cmd.Wait(); err != nil {
		return 0, err
	}

	key := binary.NativeEndian.AppendUint32(nil, 1)
	values, err := packets.LookupPerCPU(key)
	if err != nil {
		return 0, err
	}
	var total uint64
	for _, value := range values {
		total += binary.NativeEndian.Uint64(value)
	}
	return total, nil
}
```

Supply a fresh command with a bounded lifetime. Linux attaches to the
captured group even if its pathname changes. Hooks run for eligible sockets
in that cgroup's hierarchy and can coexist with other cgroup programs.
Application code defines what to count and what verdict to return.
Concurrent packets can update counters while a lookup copies the CPU slots.

`Load` borrows the reader and creates a collection without attaching programs.
ELF maps that request automatic pinning are rejected. A load failure closes
partially loaded maps and programs. Use `errors.As` with `*bpf.VerifierError` and
call `Log` for the available verifier diagnostics. Most verifier failures
retain their kernel errno. See the [loader limits](#loader-limits) for the
exceptions.

Acquiring a program or map by symbol name creates an independent owner.
Acquired references survive collection closure. Closing a borrowed group or
program handle leaves existing links attached. Close each link to remove its
attachment even if another process holds a reference to the link. Close
also releases the local descriptor if detachment fails. In-flight program
invocations may finish, and Linux can detach
links when the target cgroup is destroyed. Close map and program handles
when done, and remove the empty cgroup through its parent.

If a program uses a populated program array for tail calls, keep the
collection open while those calls are needed. Linux clears the entries
when the last userspace reference or bpffs pin is released, even if the
program is still attached. The collection holds that reference for arrays
loaded from the ELF.

## Loader limits

The pinned Cilium v0.22.0 loader has the following limits for supervisors.

- Serialize the first `Load` that creates maps or programs with process
  startup. On a host with bpffs mounted, token discovery briefly opens its
  directory without close-on-exec. A concurrent fork and exec can inherit
  the directory.
- Leave descriptor headroom during the first load and the first per-CPU map
  operation. Cilium caches discovery errors for mount information, tokens and
  the possible CPU count for the lifetime of the process. If descriptor
  exhaustion is cached, restart the loader process after restoring capacity.
- If `Load` reports `ENOTDIR` while opening a bpffs mount, check the loader's
  mount namespace for a bind mount of an individual pinned BPF object. Token
  discovery opens each candidate as a directory. Encountering the file before
  finding a token can block even an unrelated load. Correct the mount layout
  and restart the loader process to clear the cached error.
- In a user namespace with delegated bpffs, Cilium can acquire one BPF token
  for the process. It keeps the token descriptor until process exit, even if
  the first collection fails verification. If the token's authority must end
  with a load, perform the load in a short-lived process.
- For certain incompatible CO-RE relocations and unknown kernel functions,
  Cilium replaces the verifier's original errno with a diagnostic. Use the
  verifier log to diagnose these failures. An exact errno is unavailable.
- Program loading can unblock a previously blocked `SIGPROF` on the calling
  OS thread, including on a failed load. Applications that require this
  signal to stay blocked should load programs on a different thread with
  suitable credentials and namespace membership.

## Map operations

`Map.Layout` reports the ELF's key size, value size, capacity, and number of
possible CPUs. Encode records according to the object's layout. Hash and
array maps use `Lookup` and `Update`. Per-CPU hashes and arrays use
`LookupPerCPU` and `UpdatePerCPU` with one unpadded value per possible CPU,
including offline CPUs. Update modes are `Upsert`, `Insert`, and `Replace`.
Valid array slots always exist and cannot be deleted. Missing hash keys
match `ENOENT`. Lookup returns caller-owned bytes.

`Keys` is a synchronous iteration that can stop early. A new pass starts at
the first key and its order is unspecified. Concurrent mutations can cause
omissions or repetitions. If a pass would exceed the map's capacity, it
ends with `EAGAIN`. Lookups during key iteration remain independent.

The typed map API supports ordinary and per-CPU hashes and arrays. Other
facilities, including tracepoint attachment, event readers, XDP/TCX, LSM
programs, compilation, and persistent pin management, are outside this
surface. See [eBPF verification](verification.md#ebpf-verification) for the
isolated live workflow.
