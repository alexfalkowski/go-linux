# Keyring design decisions

Part of the [accepted-design index](../accepted-design.md).

See the [usage guide](../../keyring.md) for worker setup, permissions, and cleanup.

## Keep credential changes explicit

`NewSession` uses an anonymous session ring. A named session join can attach
an existing ring. A dedicated worker starts from a fresh ring so it controls
which credentials its descendants inherit. A locked Go thread keeps the
session change, possession checks, and child start on the intended Linux
credentials. Scoped lookup forwards Linux behavior, including the automatic
user-session attachment when resolving a missing current session.
[Linux 7.0 scoped key lookup](https://github.com/torvalds/linux/blob/v7.0/security/keys/process_keys.c).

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

Private workers can expire credentials with the kernel's whole-second timeout
and move links with the native atomic operation. Deny-all link restriction
prevents additions while permitting removal. Key permissions govern payload
updates. Type-specific trust policies need contracts and live fixtures for
the relevant kernel configuration. Capability discovery keeps the complete
byte vector and uses the native call because the buffer occupies a different
argument position from per-key commands.

Describe splits the fixed metadata header from the complete description and
keeps unknown permission bits. Payload reads allocate according to the kernel's
reported length and use the count of the successful read as the snapshot size.
Bound retries so repeated concurrent growth can return `EAGAIN` without
exposing a partial payload.
[Linux 7.0 key controls](https://github.com/torvalds/linux/blob/v7.0/security/keys/keyctl.c).
