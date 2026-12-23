# Keyring design decisions

Part of the [accepted-design index](../accepted-design.md).

See the [usage guide](../../keyring.md) for worker setup, permissions, and cleanup.

## Keep credential changes explicit

`NewSession` uses an anonymous session ring. A named session join can attach
an existing ring. A dedicated worker starts from a fresh ring so it controls
which credentials its descendants inherit. A locked Go thread keeps the
session change, possession checks, and child start on the intended Linux
credentials. On Linux 7.4, resolving a missing session returns the
shared user-session ring without attaching it to the thread.

`KernelRing` identifies kernel-managed rings independently of the thread's
credential scopes. Keeping it separate from `Scope` excludes creation through
`Ensure`. `Resolve` uses the kernel's search check and returns the ordinary
positive serial, preserving the validation used by all subsequent operations.
See [Linux 7.4 key lookup](https://github.com/torvalds/linux/blob/v7.4/security/keys/process_keys.c).

`RingID` and `KeyID` are separate serial number types. A ring is also a key,
so an explicit conversion exposes its metadata and lifecycle controls. Linux
links and credential references retain the object. Unlinking removes one
reference, while revoke and invalidate affect all holders.

## Use native key operations

The `x/sys/unix` bindings cover `add_key` and the selected `keyctl` commands.
Use them with project-owned types. `Request` searches the credentials of the
calling thread. Use the native syscall with a null callout because the `x/sys`
string wrapper passes a nonnull pointer even for an empty string. The null
pointer rules out key construction by `/sbin/request-key` on a miss. Keep
explicit request destinations to positive ring IDs, with zero for lookup
alone. `Search` creates no link. `Add` preserves Linux's native create-or-update
behavior, and each mutation goes to the kernel once.
[Linux 7.0 key request path](https://github.com/torvalds/linux/blob/v7.0/security/keys/request_key.c).

Provide construction as a separate `RequestWithCallout` operation. The
`x/sys/unix` request wrapper passes a nonnull pointer even for an empty
callout, which fits that operation's contract. Use native keyctl commands
for thread-local destination policy and helper authority. A separate
completion destination type prevents the requestor selector from being
mistaken for a general-purpose `RingID`. Use an authorization key's existing
payload read for callout bytes. The kernel owns validation, token revocation,
and negative caching. This preserves Linux's connection between requests
and the deployed helper without a dependency on keyutils or a separate
userspace request protocol.
[Linux 7.0 key completion and policy](https://github.com/torvalds/linux/blob/v7.0/security/keys/keyctl.c).

Private workers can expire credentials with the kernel's whole-second timeout
and move links with the native atomic operation. Deny-all link restriction
rejects ordinary link additions while permitting removal. Ring permissions
control which requestors may use a ring for key construction. Key permissions
govern payload updates. Type-specific trust policies need contracts and live
fixtures for the relevant kernel configuration. Capability discovery keeps the complete
byte vector and uses the native call because the buffer occupies a different
argument position from per-key commands.

Describe splits the fixed metadata header from the complete description and
keeps unknown permission bits. Payload reads allocate according to the kernel's
reported length and use the count of the successful read as the snapshot size.
Bound retries so repeated concurrent growth can return `EAGAIN` without
exposing a partial payload.
[Linux 7.0 key controls](https://github.com/torvalds/linux/blob/v7.0/security/keys/keyctl.c).
