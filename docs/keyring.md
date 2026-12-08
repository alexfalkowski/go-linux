# Linux keys and keyrings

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

## Scope and permissions

`NewSession` always creates an anonymous ring. Use a dedicated process and
pin the calling goroutine with `runtime.LockOSThread` before changing its
session or thread keyring. Start inheriting children on that goroutine. Let
the process or the locked goroutine exit when it no longer needs the changed
credentials. Existing Go threads may have different credentials or keyrings.

`Thread`, `Process`, and `Session` resolve relative to the calling OS thread.
`Current` returns `ENOKEY` for an absent thread or process keyring. For an
absent session ring, it can attach Linux's shared user-session ring. Use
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

`RestrictLinks` uses SetAttr permission to permanently prevent new links to
the ring. Existing links can still be removed or cleared. Set key permissions
separately to control payload updates.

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

## Requirements and coverage

Use a Linux kernel with `CONFIG_KEYS`, permitted `add_key`, `request_key`, and
`keyctl` calls, and available key quota. `GetCapabilities` returns the full
kernel capability vector. A set bit indicates kernel support. Local permissions
and security policy still apply. `SecurityLabel` returns the label visible to
the caller, or an empty string when Linux supplies no label.
The [verification guide](verification.md#keyring-verification)
describes the private-session test profile.

Helper callouts and authorization, type-specific link restrictions, shared
persistent rings, session-to-parent replacement, cryptographic operations,
and watch-queue notifications are outside the current API. Key types select
kernel-managed objects and payload rules.
