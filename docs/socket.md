# 🔌 Message sockets

`socket` provides UDP offload, Unix message sockets and Netlink transport on the [supported Linux kernel](support.md). Use the standard `net` package for TCP, UDP, Unix streams, listeners, and dialing. This package keeps message truncation and received-file ownership visible and requires no public descriptor access. Import `github.com/alexfalkowski/go-linux/v7/socket`.

## Good for

Good for local protocols that preserve message boundaries and pass open files between processes. [systemd's notification protocol](https://www.freedesktop.org/software/systemd/man/latest/sd_notify.html) uses Unix datagrams and supports transferring files to the service manager.

## Exchange messages

```go
sender, receiver, err := socket.Pair(socket.Datagram)
if err != nil {
    return err
}
defer sender.Close()
defer receiver.Close()
if err := receiver.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
    return err
}
if _, err := sender.Send([]byte("hello"), nil); err != nil {
    return err
}
buffer := make([]byte, 4096)
message, err := receiver.Receive(buffer, 0)
if err != nil {
    return err
}
if message.Flags&socket.Truncated != 0 {
    return fmt.Errorf("message exceeded receive buffer")
}
fmt.Printf("%s\n", buffer[:message.N])
```

`Pair` supports `Datagram` and `SeqPacket`. Both preserve record boundaries; each `Receive` consumes one record and discards any payload tail that does not fit. `N` counts copied bytes. `Truncated` reports lost payload; `ControlTruncated` reports ancillary loss. Empty receive buffers still consume a record. Unix empty messages return zero bytes successfully; Netlink rejects empty sends with `ENODATA`. On seqpacket sockets, peer shutdown also returns zero bytes successfully; protocols needing an EOF convention must exclude empty records. Unix pairs wait for capacity with polling and deadlines. Sends with an explicit Unix or Netlink destination return `EAGAIN` when capacity is unavailable; polling the sender cannot track destination-queue capacity. The caller chooses whether and when to retry. This also applies when the payload carries files: failed attempts close temporary duplicates and leave the borrowed inputs open.

These are message operations, so `Conn` implements `io.Closer` but deliberately does not implement stream or `net.PacketConn` interfaces that hide these results.

## Unix address namespaces

`ListenUnix` creates a bound Unix datagram endpoint. Send to another `UnixAddress`; `Message.From` identifies a named sender. The package follows [Go's `net.UnixAddr` convention](https://pkg.go.dev/net#UnixAddr): a leading `@` is readable shorthand for an abstract socket. Linux receives a leading NUL byte, not the `@` character. Abstract sockets have no filesystem entry.

| Address value | Interpretation |
| --- | --- |
| `socket.UnixAddress{Name: "/run/app.sock"}` | Filesystem socket at `/run/app.sock`. |
| `socket.UnixAddress{Name: "@app"}` | Abstract socket with kernel name `"\x00app"`. |
| `socket.UnixAddress{Name: "\x00app"}` | The same abstract socket, using its native leading NUL. |
| `socket.UnixAddress{Name: "@app", Interpretation: socket.LiteralPathname}` | Filesystem socket literally named `@app`, relative to the working directory. |

`UnixAddress{Name: "@app"}` uses Go's abstract-socket shorthand. Use `socket.UnixAddress{Name: "@app", Interpretation: socket.LiteralPathname}` when the leading `@` is part of the filesystem filename. This distinction matters when replying to native peers: a literal filesystem `@app` and abstract `@app` are separate endpoints and can exist at the same time.

Pass the complete `Message.From` value back to `Send` so replies stay in the sender's namespace. A display string from `From.String()` or `UnixAddress.Name` can be ambiguous. `Receive` and `LocalAddress` retain literal-path interpretation for leading-`@` and full-length filesystem names.

Abstract names may use up to 108 bytes including the `@` or NUL prefix. Embedded and trailing NULs are preserved. Filesystem paths may use up to 107 bytes in shorthand mode or 108 bytes with `LiteralPathname`. Filesystem paths cannot contain NULs. Returned abstract names begin with `@`. The one-byte address `@` names an abstract endpoint. Unnamed pairs have an empty `LocalAddress` name.

The caller removes filesystem socket paths after closing; neither constructor failures nor `Close` unlink existing paths. Abstract names disappear when their last reference closes.

## Pass files and credentials

Pass files with `sender.Send(payload, nil, file1, file2)` on a Unix pair, or supply a Unix destination on a bound datagram socket. At least one payload byte is required with files. The sender borrows the inputs and protects each against concurrent close while duplicating it. Temporary duplicates remain owned by the operation while it waits and close on every return path; the original files remain caller-owned. A concurrent input close can prevent duplication. Successful send queues new references; it does not consume the originals, and does not prove receipt.

`message, err := receiver.Receive(buffer, maxFiles)` accepts a limit from 0 through 253. On success, close every `message.Files` entry, including when `Truncated` is set. Received files are atomically close-on-exec and share file offsets and status flags with the originals. They may outlive either socket. Socket closure discards queued rights after the last reference to that endpoint closes.

On ancillary truncation, excess rights, or decoding failure, the package closes all received rights and returns no files. Ancillary truncation and excess rights match `EMSGSIZE`; `Message` still describes the consumed payload. The control buffer includes credential space, so the explicit file limit can reject rights even without Linux setting `ControlTruncated`. There is no retry for a consumed message. Unknown control types are ignored; timestamps, security labels, explicit credential sending, process-wide pidfd ancillary messages, and arbitrary control-message injection are outside this initial API.

`EnablePassCredentials()` requests kernel-validated per-message credentials on Unix sockets. Inspect `Message.Credentials`, which is nil when absent. `DisablePassCredentials()` clears the request. `PeerCredentials` reports the connection-time credentials recorded for a pair. Neither observation is a complete authorization policy; account for namespaces, credential changes, and file capability implications in the application.

## Identify the sending thread

On Linux 7.4, `receiver.PeerThread()` identifies the OS thread that created
a Unix pair. Another thread can send over the same endpoint. To capture that
sender, call `receiver.EnablePassThread()` before sending and use
`message, sender, err := receiver.ReceiveThread(buffer, maxFiles)`.
Check the error first. Close every received file and each non-nil thread
independently. A thread reference never counts against `maxFiles`.
If pidfd allocation fails while rights are truncated or exceed `maxFiles`,
`errors.Is` matches both the allocation error and `EMSGSIZE`.

The reference normally identifies the sending thread. A native peer with
`CAP_SYS_ADMIN` in the user namespace that owns its PID namespace can supply
another PID through `SCM_CREDENTIALS`. Linux then uses that PID for the
[thread reference](https://github.com/torvalds/linux/blob/v7.4/net/core/scm.c#L162-L173).
Do not rely on the reference alone to authorize the sender.

`tid, tgid, err := sender.IDs()` looks up the live thread and process in the
caller's PID namespace. The thread can exit before lookup. A nil sender means
no thread control was delivered. `DisablePassThread` stops delivery. Ordinary
`Receive` discards any thread reference and can report control truncation.

## Use Netlink transport

`OpenNetlink(socket.Route, socket.NetlinkAddress{})` opens and binds a raw Netlink endpoint. `Route`, `Generic`, and `Usersock` are named protocols; other nonnegative signed-32-bit Linux protocol numbers are accepted and may fail with their kernel errno. A zero local `PortID` requests automatic allocation. Obtain the actual value with `LocalAddress`; it is not necessarily the process ID, especially for multiple endpoints in one process. Send encoded bytes to `NetlinkAddress{}` for the kernel or another explicit port for user messaging. Netlink is message-oriented even though its socket type is `SOCK_RAW`.

`EnableExtendedAck`, `EnableCapAck`, and `EnableStrictCheck` request `NETLINK_EXT_ACK`, `NETLINK_CAP_ACK`, and `NETLINK_GET_STRICT_CHK`. Use the corresponding `DisableExtendedAck`, `DisableCapAck`, and `DisableStrictCheck` operations to clear them. `JoinGroup` and `LeaveGroup` use positive group IDs, not masks; `NetlinkAddress.Groups` is the older 32-bit bind/send mask. Membership and protocol operations can require privilege. These options do not encode messages, parse acknowledgements, match sequences, recover losses, or coordinate concurrent requests. Use [netlink](netlink.md) for protocol encoding and exchanges, or [netlink/route](netlink-route.md) for typed routing operations. Kernel `ENOBUFS` remains visible; payload truncation must also be handled before decoding. No suppression of loss notifications is offered.

## Lifetime, options, and errors

Constructors atomically request nonblocking and close-on-exec, establish public Go polling support, and return no owner on error. There is no blocking fallback or background goroutine. Close every successful owner; `Pair` transfers two owners. Methods are safe concurrently, but readers compete and options/operations are not transactions. Do not copy owners after use. The zero value owns nothing and error-returning methods match `os.ErrInvalid`; nil receivers are unsupported. Valid operations after closing match `os.ErrClosed`. Argument validation precedes closed-state checks. Syscall errors are wrapped in `os.PathError` and preserve `errors.Is`/`errors.As` errno matching.

`SetDeadline`, `SetReadDeadline`, and `SetWriteDeadline` affect pending and future I/O; zero clears the selected deadline. Expiration matches `os.ErrDeadlineExceeded`. `Close` interrupts pending I/O. `SetReadBuffer` and `SetWriteBuffer` request positive signed-32-bit byte counts through `SO_RCVBUF`/`SO_SNDBUF`; Linux doubles requests for accounting and applies limits. They do not guarantee a particular usable queue size. No adoption, raw descriptor export, stream connection management, Internet sockets, or half-close operation is provided.

Executable examples are in [socket/example_test.go](../socket/example_test.go). Linux contracts are documented in [socket(7)](https://man7.org/linux/man-pages/man7/socket.7.html), [unix(7)](https://man7.org/linux/man-pages/man7/unix.7.html), [netlink(7)](https://man7.org/linux/man-pages/man7/netlink.7.html), [sendmsg(2)](https://man7.org/linux/man-pages/man2/sendmsg.2.html), and [recvmsg(2)](https://man7.org/linux/man-pages/man2/recvmsg.2.html). See [verification](verification.md) for the repository harness and [design rationale](agents/accepted-design/socket.md) for boundary and ownership decisions.

## UDP offload

Use an existing `*net.UDPConn`. The caller retains ownership and controls deadlines.
On a connected sender, the following sends two 1200-byte datagrams and a
100-byte tail in one call. On an unconnected sender, pass a destination
`*net.UDPAddr` in place of `nil`.

```go
_, err := socket.SendUDPSegments(sender, make([]byte, 2500), 1200, nil)
if err != nil {
    return err
}
```

Call `socket.EnableUDPGRO(receiver)` before traffic arrives and check its error.
This changes the socket for all readers. Keep GRO enabled for the socket's
lifetime, or stop incoming traffic and drain the receive queue with
`socket.ReceiveUDP` before calling `socket.DisableUDPGRO(receiver)`.
[Linux checks the setting at receive time](https://github.com/gregkh/linux/blob/v7.3.8/net/ipv4/udp.c#L2001-L2002).
Disabling GRO too early can make a queued group look like a single datagram
with `SegmentSize == 0` and neither truncation flag set.

Reuse both buffers across reads. Allow extra control space for other socket options.
Check `msg.Flags` even on success. A short payload buffer loses bytes, and a
short control buffer can hide datagram boundaries. Both can happen on one read.

```go
payload := make([]byte, 65536)
control := socket.NewUDPGROBuffer()
msg, err := socket.ReceiveUDP(receiver, payload, control)
if err != nil {
    return err
}
if msg.Flags&(socket.Truncated|socket.ControlTruncated) != 0 {
    return io.ErrShortBuffer
}
data := payload[:msg.N]
if msg.SegmentSize == 0 {
    handle(msg.From, data)
} else {
    for datagram := range slices.Chunk(data, msg.SegmentSize) {
        handle(msg.From, datagram)
    }
}
```

Coalescing is optional. Each read may deliver one ordinary datagram or a
group. Copy any data retained by the handler before reusing the payload buffer.
