# 🔑 Linux keys and keyrings

Use `keyring` to make a kernel credential available to an isolated worker or
its descendants. For example, a worker can create a private session, add a
key, and start a cooperating program from the same OS thread. The program
inherits the session ring across fork and exec and can search it by key type
and description, subject to Linux credential and permission checks.

```go
runtime.LockOSThread() // Keep the worker's session on this thread until exit.
session, err := keyring.NewSession()
if err != nil {
    return err
}
key, err := session.Add(keyring.User, "worker-token", []byte{1, 2, 3})
if err != nil {
    return err
}

// cmd is the worker's *exec.Cmd. Its program can use keyring.Session.Current().
err = cmd.Run()
return errors.Join(err, session.Unlink(key))
```

The [executable example](../keyring/example_test.go) requests an existing key,
reads its payload, and removes its link. Keep credential payloads out of logs
and avoid sensitive data in descriptions. Use `Logon` for opaque bytes that
only the kernel can read. Linux requires a `prefix:` in a logon description.
Other type names can be passed as `keyring.Type` when available on the runner.
Linux validates each type's payload and permitted operations.

## Look up a kernel keyring

On Linux 7.4, use `keyring.BPF.Resolve()`, `keyring.DMVerity.Resolve()`, or
`keyring.FSVerity.Resolve()` to look up the kernel's `.bpf`, `.dm-verity`, or
`.fs-verity` keyring. For example, to inspect the filesystem verity ring
with search and view permission, use the following code.

```go
ring, err := keyring.FSVerity.Resolve()
if err != nil {
    return err
}
description, err := keyring.KeyID(ring).Describe()
if err != nil {
    return err
}
fmt.Println(description.Name)
```

Lookup leaves the calling thread's session unchanged. An unavailable ring
returns `ENOKEY`. Linux can deny search with `EACCES`. Kernel configuration,
boot settings and loaded modules determine which rings exist. The ID neither
pins a ring nor grants access. Resolve it again if its module is reloaded.

## Scope and permissions

`NewSession` always creates an anonymous ring. Use a dedicated process and
pin the calling goroutine with `runtime.LockOSThread` before changing its
session or thread keyring. Start inheriting children on that goroutine. Let
the process or the locked goroutine exit when it no longer needs the changed
credentials. Existing Go threads may have different credentials or keyrings.

`Thread`, `Process`, and `Session` resolve relative to the calling OS thread.
`Current` returns `ENOKEY` for an absent thread or process keyring. For an
absent session ring, Linux 7.4 returns the shared user-session ring without
installing it in the thread's credentials. Use
`NewSession` before making private changes. `Ensure` lets Linux create a
missing scoped ring or replace a shared user-session ring with a private one.

`Describe` reads the owner's UID, GID, permissions, type, and full description.
`SetPermissions` replaces all four permission classes. Linux uses `Owner`
for the owner. For a nonowner in the key's group, Linux uses `Group` when
that mask is nonzero. With a zero group mask, the same group members receive
the rights in `Other`. The possessor's rights supplement the selected class.
A worker that can search for a `User` key
through its inherited session possesses the key and can read its payload
even when the `Read` bit is clear. A serial number alone confers no possession.

`ChangeOwner` uses IDs in the calling user namespace and accepts `KeepID`
independently for UID and GID. Linux applies its authorization and quota rules.
Grant Search outside the possessor class only when that access is intended.
Linux can let callers with direct Search permission join a named nested ring
as a session ring.
[Linux key permissions and possession](https://man7.org/linux/man-pages/man7/keyrings.7.html).

## Links and payloads

`RingID.New` creates a nested keyring. `Add` links a new key, or updates a
matching key if Linux supports it for that type. When Linux instead creates a
replacement, any other links to the original key retain that original key.
`Search` can traverse nested rings. `Link` adds or replaces a direct link, and
`Unlink` removes one direct link. `Clear` removes all direct links with Write
permission. Independently linked keys remain available. Cast a ring's ID to
`KeyID` to describe it, change its permissions or ownership, read its security
label, set an expiry, revoke it, or invalidate it.

`source.Move(key, destination, keyring.MoveExclusive)` atomically transfers a
direct link. Coordinate writers from key selection through the move if the
source link can be replaced. Kernels that check the source key's identity
return `ENOENT` when the source now holds a different key. The original
Linux 7.0 implementation matched by type, domain tag, and description and
could remove the replacement and link the old key into the destination.
`MoveExclusive` fails with `EEXIST` on a destination conflict. Use
`MoveReplace` to allow replacement. Moving requires Write permission on both
rings and Link permission on the supplied key.
[Linux 7.0 link removal](https://github.com/torvalds/linux/blob/v7.0/security/keys/keyring.c#L1388-L1403).

`RestrictLinks` requires SetAttr and installs Linux's permanent deny-all
restriction on ordinary link additions. Existing links can still be removed
or cleared. To prevent workers from caching requested keys in that ring,
remove their effective Write and SetAttr permissions before giving them
access and provide a separate writable ring for construction. Set permissions
on the keys themselves to control payload updates.

IDs are numeric identities. Go values can be copied and have no close step.
Linux may reuse a serial after collection. The last unlink can make a key
eligible for collection. `Revoke` and `Invalidate` affect all holders and
allow kernel cleanup. Coordinate related operations such as search followed
by update if other workers may change the links between calls.

`Read` returns complete bytes from one successful kernel read. Concurrent
growth can cause `EAGAIN` after repeated attempts. `Update` replaces the payload
when the type permits it. Invalid local inputs match `os.ErrInvalid`. Native
errors remain available through `errors.Is`, including missing keys, permission
denial, revoked and expired keys, and unsupported reads. Linux may report a
missing key after it has been collected.

## Requests and expiry

In a worker that inherits or creates a private session, call
`keyring.Request(keyring.User, "worker-token", 0)` to resolve an existing
credential. Linux searches the calling OS thread's thread, process, and
session keyrings, including searchable descendants. To link the match into
another ring, pass its positive `RingID` and ensure the destination grants
Write and the key grants Link. Linux installs the link before waiting for
construction and validating the key. An error at either step can leave the
destination with a new or replaced link. If publication must follow successful
lookup, pass zero and call `destination.Link(key)` after `Request` succeeds.
An ID returned from a request has the same lifetime as an ID returned from a
search.

`Request` passes a null callout, so a miss cannot start `/sbin/request-key`.
Linux normally returns `ENOKEY` for a miss. It may return the cached error
from a negative key, or wait interruptibly on a key already under construction.
There is no Go context or deadline for that wait. Keep request and session
setup on the intended locked thread. [Linux 7.0 request behavior](https://github.com/torvalds/linux/blob/v7.0/security/keys/request_key.c).

Use `key.SetTimeout(30 * time.Second)` to expire a temporary credential in all
rings that link it. Linux computes the expiry from wall-clock seconds. Supply
a whole number of seconds through the unsigned 32-bit limit. Zero removes the
timeout. The call requires SetAttr or authority to instantiate the key.
Expired keys become unusable before Linux garbage-collects their links. A
lookup may return `EKEYEXPIRED` or `ENOKEY` as the state changes.

A successful payload update on a `User` or `Logon` key clears its timeout
across all links. The update requires only Write permission on the key, even
in a ring protected by `RestrictLinks`. To enforce a deadline, finish payload
updates and remove untrusted callers' effective Write and SetAttr permissions
on the key before the supervisor calls `SetTimeout`. Account for rights
granted through possession as well as the owner, group, or other class.
[Linux 7.0 payload update](https://github.com/torvalds/linux/blob/v7.0/security/keys/user_defined.c#L94-L112).

## Requests through a configured helper

Use `keyring.RequestWithCallout(keyring.User, "worker-token", "lookup-hint", session)`
when the deployment has configured a Linux request-key helper. The callout
can be empty to request construction without a hint. Linux sends it through
an authorization key. Keep secrets out of descriptions and callout strings.
The kernel normally invokes `/sbin/request-key` in the host's environment.
The library relies on the host's helper configuration and starts no process
directly. [Linux key request service](https://docs.kernel.org/security/keys/request-key.html).

Pass a positive destination to link an existing or newly constructed key
there. A zero destination leaves existing links alone and uses the thread's
default destination for a new key. For a dedicated worker, a private session
or thread ring limits where the key is cached. `DefaultRequestDestination`
reads the current OS thread's policy. `SetDefaultRequestDestination` returns
the previous value for restoration and can create a thread or process ring.
Across `exec`, Linux preserves this policy and clears both rings. With
`RequestThread`, Linux tries the thread, process, session, and user-session
rings in order. `RequestProcess` starts at the process ring. To cache a new
key privately on a thread after `exec`, call `keyring.Thread.Ensure()` on
the locked requesting thread, check the error, and pass the returned positive
ring ID to `RequestWithCallout`.
The policy also affects implicit kernel requests on that thread. The per-user
options share caches with other processes of that user. The requestor option
reuses the original destination when the thread has assumed valid authority,
and otherwise falls back through thread, process, session, and user-session
rings.

The first request waits for the helper to exit. A request that finds a key
under construction can wait interruptibly. Neither wait accepts a Go context.
Linux may link the key before construction or final validation. A failed
call can leave a negative key in the destination and repeated requests can
receive its cached errno without starting the helper. Negative timeouts use
kernel wall-clock seconds. An expired negative key permits a fresh request,
subject to the same permissions and quota.

A cooperating helper receives the pending key's ID from the kernel. Pin the
helper goroutine before calling `key.AssumeAuthority()` and keep it pinned
through completion or release. While the authority is valid, `Request` and
`RequestWithCallout` search for ordinary keys in the helper's rings first,
then in the requestor's searchable credential rings. For a helper's own
credentials, use `RingID.Search` on a trusted ring and its trusted descendants.
[Linux credential keyring search](https://github.com/torvalds/linux/blob/v7.0/security/keys/process_keys.c#L496-L535).

The returned authorization key's `Read` method supplies the callout bytes.
`key.Instantiate(payload, keyring.CompleteToRequestor)`
completes the key and selects the destination recorded in the token. A
positive `keyring.CompletionDestination(ring)` selects a writable ring.
`keyring.CompleteWithoutLink` leaves existing request links in place without
adding a link. `Reject` caches a supplied Linux errno and `Negate` caches
`ENOKEY`. Both take a whole-second lifetime, with zero for immediate expiry.

Completion invalidates the token. `Reject` and `Negate` can complete the
negative key and invalidate the token even when allocating the destination
link fails. `ReleaseAuthority` clears the thread's authority and leaves the
request pending. A helper that still possesses the valid token can assume it again.
Linux checks authority for the pending key on every completion operation.
The [executable request example](../keyring/example_test.go) shows the
requestor side, and the [fixture](../keyring/request_fixture_test.go)
shows completion using synthetic credentials.

## Requirements and coverage

Use a Linux kernel with `CONFIG_KEYS`, permitted `add_key`, `request_key`, and
`keyctl` calls, and available key quota. `GetCapabilities` returns the full
kernel capability vector. A set bit indicates kernel support. Local permissions
and security policy still apply. `SecurityLabel` returns the label visible to
the caller, or an empty string when Linux supplies no label.
The [verification guide](verification.md#keyring-verification)
describes the private-session test profile.

Type-specific link restrictions, shared persistent rings, session-to-parent
replacement, cryptographic operations, and watch-queue notifications are
outside the current API. Key types select kernel-managed objects and payload
rules.
