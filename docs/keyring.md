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

The [executable example](../keyring/example_test.go) reads an opaque payload
and removes the link in a bounded worker. Keep credential payloads out of logs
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
`Unlink` removes one direct link. Cast a ring's ID to `KeyID` to describe,
change permissions or ownership, revoke, or invalidate that ring.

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

## Requirements and coverage

Use a Linux kernel with `CONFIG_KEYS`, permitted `add_key` and `keyctl` calls,
and available key quota. The [verification guide](verification.md#keyring-verification)
describes the private-session test profile.

Request-key helpers, expiry configuration, keyring clearing, atomic moves,
link restrictions, capability discovery, and security label inspection are
outside the current API. Shared persistent rings, session-to-parent
replacement, cryptographic operations, and watch-queue notifications are
outside the private workload-ring contract.
