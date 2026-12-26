# 🔎 TCP socket diagnostics

`netlink/sockdiag` queries Linux for TCP sockets visible in a network namespace, including sockets opened by other applications. Use it to sample listening sockets, find connections by state, or collect queue statistics. [Package reference](https://pkg.go.dev/github.com/alexfalkowski/go-linux/v7/netlink/sockdiag) · [Linux socket diagnostics](https://man7.org/linux/man-pages/man7/sock_diag.7.html)

## List TCP sockets

```go
deadline := time.Now().Add(5 * time.Second)
conn, err := sockdiag.OpenWithDeadline(netlink.Options{}, deadline)
if err != nil {
    return err
}
defer conn.Close()

sockets, err := conn.TCP(sockdiag.IPv4, sockdiag.Listen, sockdiag.Established)
if err != nil {
    return err
}
for _, socket := range sockets {
    fmt.Println(socket.Local, socket.Remote, socket.State, socket.ReceiveQueue, socket.SendQueue)
}
```

`OpenWithDeadline` sets an absolute deadline for request I/O after opening the socket. It closes the connection on setup failure. Use `SetDeadline` to renew the deadline or pass `time.Time{}` to clear it.

Import `github.com/alexfalkowski/go-linux/v7/netlink` and `github.com/alexfalkowski/go-linux/v7/netlink/sockdiag`, along with `fmt` and `time`. Pass `sockdiag.IPv6` for IPv6. Omit the states to request all states for the selected family. Linux applies the state filter and determines the reported state. For example, `SYNReceived` includes pending handshake requests, and sockets selected by `BoundInactive` can be reported in the closed state. [Executable TCP example](../netlink/sockdiag/example_test.go) · [Linux INET diagnostic implementation](https://github.com/torvalds/linux/blob/v6.12/net/ipv4/inet_diag.c)

`Local` and `Remote` are numeric `netip.AddrPort` values without zone identifiers. An IPv6 record preserves IPv4-mapped IPv6 addresses. A listener's remote endpoint is the family's unspecified address with port zero.

| Socket state | `ReceiveQueue` | `SendQueue` |
| --- | --- | --- |
| Listening | Connections pending accept | Configured accept backlog limit |
| Established | Bytes available to read | Bytes queued for sending, including bytes sent but still awaiting acknowledgement |

Linux supplies the queue values for each state. Keep listening and established values separate when aggregating because they have different units. [Linux TCP queue implementation](https://github.com/torvalds/linux/blob/v6.12/net/ipv4/tcp_diag.c)

## Ownership, errors, and limits

`Open` binds the diagnostics connection to the calling thread's current network namespace. When observing a different namespace, open the connection after entering it on a dedicated thread. `Close` releases the diagnostics connection and interrupts its pending I/O. The records are observations of a changing system and acquire no references to the observed sockets. Each call performs a separate dump that can reflect changes made while Linux is collecting the records. [Namespace entry](namespace.md#change-a-dedicated-thread)

An empty successful query returns a nil slice. An invalid family or unknown requested state returns `os.ErrInvalid`. A malformed record returns `netlink.ErrMalformed`. An unexpected reply type or family returns `netlink.ErrUnexpectedReply`. Record validation covers the fixed header and attribute framing. Attribute payloads are ignored. Transport errors, including `netlink.ErrDumpInterrupted` and `netlink.ErrLimit`, are preserved. A failed call returns a nil slice even when Linux had already reported some records. Record errors after a complete exchange leave the connection usable. An incomplete exchange can close it, including after a receive deadline expires. A subsequent sample requires a new connection in that case. [Netlink exchange and recovery](netlink.md)

The kernel must support Internet socket diagnostics and the selected IP family, and process policy must permit the diagnostics exchange. See the repository's [Netlink isolation instructions](verification.md#netlink-isolation) for its live verification requirements.
