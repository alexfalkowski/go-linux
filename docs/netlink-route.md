# Routing Netlink

`netlink/route` provides typed interface, IPv4/IPv6 address, and routing-table operations over [netlink](netlink.md). It owns request and notification sockets internally. Use standard `net` for ordinary network I/O; use this package for Linux interface configuration, routing identifiers, and multicast changes. See the [package reference](https://pkg.go.dev/github.com/alexfalkowski/go-linux/v2/netlink/route) and [rtnetlink(7)](https://man7.org/linux/man-pages/man7/rtnetlink.7.html).

## Good for

Good for network inventory, interface configuration, and routing agents that react to kernel changes. [iproute2's ip route implementation](https://github.com/iproute2/iproute2/blob/main/ip/iproute.c) uses the same routing Netlink mechanism for route queries and mutations.

## Read current state

```go
conn, err := route.Open(netlink.Options{Validation: netlink.StrictValidation})
if err != nil {
    return err
}
defer conn.Close()

if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
    return err
}
links, err := conn.Links()
if err != nil {
    return err
}
for _, link := range links {
    fmt.Println(link.Index, link.Name, link.MTU, link.Flags&route.Up != 0)
}
```

Import `github.com/alexfalkowski/go-linux/v2/netlink/route` and `github.com/alexfalkowski/go-linux/v2/netlink`, plus the standard packages used above. `Addresses(route.IPv4)` and `Routes(route.IPv6)` select exactly one IP family; zero and other families are invalid. `Links` lists interfaces independently of IP configuration. The executable examples cover interface and route listing.

Each list is a separate kernel dump, not an atomic snapshot or transaction. A failed, interrupted, oversized, or malformed dump returns a nil list. An empty successful dump returns an empty slice. Results remain valid after subsequent calls and Close. Interface indices and other identifiers can be reused after removal.

`Link.Flags` preserves Linux `IFF_*` values, which differ from `net.Flags`. `Link.MasterIndex` identifies the master interface in the same namespace, with zero indicating no reported master. `Address.Prefix` retains the local host bits: `192.0.2.1/24` is an address, not the masked route prefix `192.0.2.0/24`. Linux `IFA_LOCAL` wins over `IFA_ADDRESS`; a differing `IFA_ADDRESS` appears as `Peer`. The full `IFA_FLAGS` attribute overrides the header's eight-bit fallback. `Route.Source` is a source selector, distinct from `PreferredSource`. `Table` retains full 32-bit IDs, including an `RTA_TABLE` override of the fixed header.

Records retain all original `Attributes`, including unknown IDs, output flags, nested route data, cache lifetimes, and link-kind metadata. The typed fields interpret a bounded subset. In particular, an absent route `Gateway` or zero `Index` does not mean there are no next hops: advanced route forms remain in Attributes. `ParseLink`, `ParseAddress`, `ParseRoute`, and `ParseEvent` also decode messages obtained through the base Netlink package. These parsers borrow attribute bytes from the input; they reject malformed interpreted fields and duplicate interpreted attributes while preserving unknown attributes and repetitions. They do not validate the schemas of opaque attributes.

## Change configuration

Mutations need applicable `CAP_NET_ADMIN` and kernel support in the connection's network namespace. `Open` captures the calling thread's current namespace through socket creation; this package does not change namespaces. Check each returned error. Changes persist after closing the connection, and address/link deletion can remove associated routes.

`AddLink` creates a `route.Dummy` or `route.Bridge` with exclusive-create semantics and kernel defaults. The corresponding driver must be available and requesting it can trigger module autoloading. List links to obtain the assigned index. `ChangeLink(index, route.LinkChange{Flags: route.Up, Change: route.Up})` brings an interface up. `Change: route.Up` with zero Flags brings it down. Name and nonzero MTU optionally rename the link or set its MTU. Only the documented mutable flag mask is accepted, and Flags must be a subset of Change. Zero Name and MTU leave those properties untouched. A multi-property change can partially apply before a kernel error. `DeleteLink(index)` asks Linux to remove that interface, subject to device restrictions.

### Connect a workload to a bridge

Create both veth endpoints in the source network namespace, then use the indices from `Links` to attach the host endpoint and move the peer. Run these mutations in a network namespace you administer. The target is a live network `*namespace.Handle`, such as one opened from a child process's `/proc/<pid>/ns/net`. [Namespace usage guide](namespace.md).

```go
if err := conn.AddLink("bridge0", route.Bridge); err != nil {
    return err
}
if err := conn.AddVeth(route.VethConfig{Name: "host0", PeerName: "peer0"}); err != nil {
    return err
}
// Resolve bridgeIndex, hostIndex, and peerIndex by name with conn.Links().
if err := conn.SetLinkMaster(hostIndex, bridgeIndex); err != nil {
    return err
}
if err := conn.MoveLink(peerIndex, target, route.LinkMove{Name: "eth0"}); err != nil {
    return err
}
```

`AddVeth` creates the pair in one exclusive request. Use distinct literal names from 1 to 15 bytes. Deleting either endpoint removes both, even across namespaces. Deleting a bridge detaches its ports. `ClearLinkMaster` detaches one port while keeping its link. Replacing a master can detach the old one before Linux rejects the new one. Use `Links` and `MasterIndex` to reconcile the state after an error. [Veth creation and deletion example](../netlink/route/example_test.go).

`MoveLink` borrows the target handle and requires administration privileges for both namespaces. With `LinkMove{}`, the old name must be free in the destination. Supply a literal `Name` to request a rename, including when the target is the source namespace. Linux can move a link first and then reject the rename, leaving the link in the target under its old name. A move brings the link down and can remove namespace-local configuration, including addresses, routes, or master membership. The index may change. Observe both namespaces after an ambiguous result and resolve the link in the target before configuring it. Open a target connection on a dedicated locked goroutine or inside the workload process. `MoveLink` itself leaves the calling thread's namespace unchanged. [Namespace entry and connection example](namespace.md#change-a-dedicated-thread).

Bring the bridge, port, and peer links up as needed. Use `AddAddress` and `AddRoute` for the workload's IP configuration and standard `net` for traffic. This API uses the bridge driver's defaults for STP and VLAN configuration. Closing a connection or a namespace handle releases that reference. When the kernel destroys a namespace containing either veth endpoint, it removes the pair.

### Configure addresses and routes

For an existing positive interface index, the address request is explicit:

```go
config := route.AddressConfig{
    Index: index,
    Prefix: netip.MustParsePrefix("192.0.2.1/24"),
    Flags: route.NoPrefixRoute,
}
if err := conn.AddAddress(config); err != nil {
    return err
}
// Later, when removal is intended:
if err := conn.DeleteAddress(config); err != nil {
    return err
}
```

`AddressConfig` supports an optional same-family peer, IPv4 broadcast/label, scope, `NoDAD`/`NoPrefixRoute`, and automatic prefix-route priority. An invalid peer means use the local address; invalid optional broadcast means omit it. Zone suffixes are not inputs: Index supplies the interface identity. Host bits in Prefix are preserved. Add/change omit cache lifetimes and request permanent lifetime; finite lifetimes and address generation policies are outside this API.

`AddAddress` uses `CREATE|EXCL`; `ChangeAddress` uses `REPLACE`. Linux can create an absent address on replacement, even without CREATE. IPv4 replacement updates lifetime and prefix-route priority while retaining existing flags, scope, label, peer, and broadcast. IPv6 modification follows its kernel rules, including flag changes. Replacement is not a general rewrite of every config field. Delete uses the local/peer/prefix identity. Zero priority requests the kernel default on creation; on replacement, it resets IPv4 priority to its default but preserves an existing IPv6 priority.

`AddRoute`, `ChangeRoute`, and `DeleteRoute` accept `RouteConfig`. Destination must be a valid, masked IP prefix; default routes are explicitly `0.0.0.0/0` or `::/0`. Optional Gateway and PreferredSource must be unzoned and in the destination family. Index selects an output interface; zero leaves selection to Linux. Table zero selects MainTable, including for deletion. Protocol/Type zero use BootProtocol/Unicast for add/change and remain unspecified selectors on delete. Priority zero omits the metric, which can act as a wildcard on delete. Scope zero is Universe; callers normally choose LinkScope for an IPv4 direct route. Unicast, Local, Blackhole, Unreachable, and Prohibit are the accepted mutation types; device and family restrictions remain kernel errors.

Route add uses `CREATE|EXCL`; change uses `REPLACE` without CREATE. Linux chooses replacement identity, including the route metric. This does not implement a userspace delete/recreate sequence or an existence preflight. Deletion can match unspecified fields as wildcards; provide enough identity to select the intended route. Separate request configs prevent accidentally replaying opaque multipath or encapsulated observations as simpler routes.

## Observe changes

`Listen(netlink.Options{}, route.LinkGroup, route.IPv4AddressGroup, route.IPv6AddressGroup, route.IPv4RouteGroup, route.IPv6RouteGroup)` opens a separate socket with numeric memberships. Supply at least one supported group. SetReadDeadline bounds `ReadEvents`, which returns one datagram's events. Exactly one of Event.Link, Address, or Route is set. `NewLink`, `NewAddress`, and `NewRoute` report both creation and changes; the corresponding `Del*` types report removal. A notification is not a transaction boundary, and one mutation may emit multiple notifications.

Notifications can be lost. `ENOBUFS`, `netlink.ErrTruncated`, and unsupported or malformed records return an error with no partial batch. The listener stays open, including after deadline expiration; rebuild state over a separate request connection when continuity is lost. Returned records remain valid after later reads and Close. There is no atomic subscribe-and-dump handshake or automatic reconciliation. Consumers own scheduling and any channels; concurrent readers compete for datagrams.

## Ownership, errors, and limits

Open/Listen return nil and release all acquired sockets/memberships on failure. Owners must be used through pointers and not copied. Zero owners return `os.ErrInvalid`; repeated Close and valid operations after Close match `os.ErrClosed`. Validation happens before I/O, so invalid arguments still match `os.ErrInvalid` on a closed connection. Constructors accept the base package's explicit receive/accumulation limits; zero options use its defaults. Deadlines default to unbounded, so set them for bounded waits.

Requests serialize per connection. Close and deadline setters can interrupt active I/O; deadlines do not bound waiting for the request lock. An incomplete exchange closes the underlying request connection, preventing unread replies from affecting later requests. A fully drained dump with a typed-decoding error leaves it open. Completed kernel rejections preserve errno and extended error diagnostics through `*netlink.Error`, and leave it usable. Receive timeout matches `os.ErrDeadlineExceeded`. No transport error proves a mutation was not applied, and the package never retries or rolls back mutations.

Traffic control, neighbors and rules, route lookup, other virtual link types, bridge tuning, multipath and nexthop-object mutations, route encapsulation and metrics nests, finite address lifetimes, and transactions are outside this operation set. The [design note](agents/accepted-design/netlink-route.md) explains the boundaries. [Verification](verification.md#netlink-isolation) owns runner commands and isolation, and [verification limits](verification-limits.md) records missing execution evidence.

Neighbor, rule, and nexthop messages have distinct Linux message formats. NAT and firewall policy belong to a separate Netfilter integration. [Linux 7.0 routing UAPI](https://github.com/torvalds/linux/blob/v7.0/include/uapi/linux/rtnetlink.h), [container lifecycle composition](support.md#compose-a-container-lifecycle).
