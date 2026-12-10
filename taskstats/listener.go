//go:build linux

package taskstats

import (
	"errors"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alexfalkowski/go-linux/v7/netlink"
	"github.com/alexfalkowski/go-linux/v7/sched"
	"github.com/alexfalkowski/go-linux/v7/socket"
	"golang.org/x/sys/unix"
)

const (
	datagramSize      = 64 << 10
	registrationLimit = 1 << 20
	controlTimeout    = 5 * time.Second
	// NET_NS_INIT_ID from the Linux nsfs UAPI.
	initialNetworkID = 7
)

// Open acquires the taskstats socket for the selected logical CPUs. Call
// Subscribe before starting the workload. The set must be nonempty. Open
// requires CONFIG_TASKSTATS, procfs, and the initial network namespace.
// Failure closes all acquired sockets and returns no listener.
func Open(cpus sched.CPUSet) (*Listener, error) {
	ids := cpus.CPUs()
	if len(ids) == 0 {
		return nil, os.ErrInvalid
	}

	// The namespace check and both socket opens refer to this Linux thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := checkNetworkNamespace(); err != nil {
		return nil, err
	}

	deadline := time.Now().Add(controlTimeout)
	family, err := lookupFamily(deadline)
	if err != nil {
		return nil, err
	}

	mask := cpuList(ids)
	register, err := subscriptionRequest(family, unix.TASKSTATS_CMD_ATTR_REGISTER_CPUMASK, mask)
	if err != nil {
		return nil, err
	}
	deregister, err := subscriptionRequest(family, unix.TASKSTATS_CMD_ATTR_DEREGISTER_CPUMASK, mask)
	if err != nil {
		return nil, err
	}

	conn, err := socket.OpenNetlink(socket.Generic, socket.NetlinkAddress{})
	if err != nil {
		return nil, err
	}
	address, err := conn.LocalAddress()
	if err != nil {
		conn.Close()
		return nil, err
	}
	return &Listener{
		conn: conn, family: family, portID: address.(socket.NetlinkAddress).PortID,
		register: register, deregister: deregister, buffer: make([]byte, datagramSize),
	}, nil
}

const (
	idle uint32 = iota
	subscribed
	stopping
	closed
)

// Listener owns a taskstats socket. Methods may be called concurrently. Use
// one reader to preserve receive order. The zero value returns os.ErrInvalid
// from every method. Do not copy a Listener after use.
type Listener struct {
	conn       *socket.Conn
	pending    [][]Record
	buffer     []byte
	register   netlink.Message
	deregister netlink.Message
	controlMu  sync.Mutex
	readMu     sync.Mutex
	state      atomic.Uint32
	portID     uint32
	sequence   uint32
	family     uint16
}

// Subscribe registers the selected CPUs and waits for the kernel acknowledgement.
// It requires CAP_NET_ADMIN and the initial user and PID namespaces. Calling
// Subscribe on an active subscription matches os.ErrInvalid. On error the
// caller still owns the listener and must Close it. An uncertain registration
// is rolled back before returning. If rollback also fails, only Close can retry
// cleanup. Control exchanges each use a five-second deadline.
func (l *Listener) Subscribe() error {
	if l.conn == nil {
		return os.ErrInvalid
	}
	l.controlMu.Lock()
	defer l.controlMu.Unlock()

	switch l.state.Load() {
	case subscribed:
		return os.ErrInvalid
	case stopping, closed:
		return os.ErrClosed
	}

	header, err := l.sendRequest(l.register)
	if err != nil {
		return err
	}
	err = l.readRegistration(header)
	if err == nil {
		err = l.conn.SetDeadline(time.Time{})
		if err == nil {
			l.state.Store(subscribed)
			return nil
		}
	}
	l.pending = nil
	// A matching negative registration acknowledgement rejects the request.
	// A missing acknowledgement leaves registration uncertain.
	if _, rejected := errors.AsType[*netlink.Error](err); rejected {
		return err
	}
	l.state.Store(stopping)
	if rollbackErr := l.removeSubscription(); rollbackErr != nil {
		return errors.Join(err, rollbackErr)
	}
	l.state.Store(idle)
	return err
}

// ReadRecords returns all exit records from one datagram in wire order. Call
// Subscribe first. Errors return no records. Errors matching syscall.ENOBUFS
// or netlink.ErrTruncated report loss. Invalid records match netlink.ErrMalformed.
// Linux can also drop records without a notification.
func (l *Listener) ReadRecords() ([]Record, error) {
	l.readMu.Lock()
	defer l.readMu.Unlock()
	if err := l.readState(); err != nil {
		return nil, err
	}
	if len(l.pending) != 0 {
		records := l.pending[0]
		l.pending[0] = nil
		l.pending = l.pending[1:]
		return records, nil
	}
	messages, _, err := l.receive()
	if l.state.Load() != subscribed {
		return nil, os.ErrClosed
	}
	if err != nil {
		return nil, err
	}
	return decodeRecords(messages, l.family)
}

func (l *Listener) readState() error {
	switch l.state.Load() {
	case subscribed:
		return nil
	case idle:
		return os.ErrInvalid
	default:
		return os.ErrClosed
	}
}

// SetReadDeadline bounds pending and future reads on a subscribed listener.
// Zero clears the deadline. Expiry matches os.ErrDeadlineExceeded. Records
// already buffered during registration remain available.
func (l *Listener) SetReadDeadline(deadline time.Time) error {
	l.controlMu.Lock()
	defer l.controlMu.Unlock()
	if err := l.readState(); err != nil {
		return err
	}
	return l.conn.SetReadDeadline(deadline)
}

// Close interrupts readers and waits for acknowledgement of deregistration
// before releasing the socket. If removal cannot be confirmed, the port
// remains owned and reads stop. Keep the listener, restore the registration
// privileges if necessary, and retry Close. After release, Close matches
// os.ErrClosed.
func (l *Listener) Close() error {
	if l.conn == nil {
		return os.ErrInvalid
	}
	l.controlMu.Lock()
	defer l.controlMu.Unlock()

	state := l.state.Load()
	if state == closed {
		return os.ErrClosed
	}
	if state != idle {
		l.state.Store(stopping)
		if err := l.conn.SetReadDeadline(time.Now()); err != nil {
			return err
		}
		l.readMu.Lock()
		defer l.readMu.Unlock()
		l.pending = nil
		if err := l.removeSubscription(); err != nil {
			return err
		}
	}
	l.state.Store(closed)
	return l.conn.Close()
}

func (l *Listener) sendRequest(request netlink.Message) (netlink.Header, error) {
	if err := l.conn.SetDeadline(time.Now().Add(controlTimeout)); err != nil {
		return netlink.Header{}, err
	}
	l.sequence++
	request.Header.Sequence = l.sequence
	if err := send(l.conn, request); err != nil {
		return netlink.Header{}, err
	}
	return request.Header, nil
}

func (l *Listener) readRegistration(request netlink.Header) error {
	var bufferedBytes int
	for {
		messages, n, err := l.receive()
		if err != nil {
			return err
		}
		records, acknowledged, err := registrationDatagram(messages, request, l.portID)
		if err != nil {
			return err
		}
		if len(records) != 0 {
			bufferedBytes += n
			if bufferedBytes > registrationLimit {
				return netlink.ErrLimit
			}
			l.pending = append(l.pending, records)
		}
		if acknowledged {
			return nil
		}
	}
}

func (l *Listener) removeSubscription() error {
	header, err := l.sendRequest(l.deregister)
	if err != nil {
		return err
	}
	for {
		messages, _, err := l.receive()
		if err != nil {
			return err
		}
		for _, message := range messages {
			// Discard queued exits and delayed replies to earlier requests.
			if message.Header.Type == netlink.ErrorMessage && message.Header.Sequence == header.Sequence {
				return subscriptionAck(message, header, l.portID)
			}
		}
	}
}

func checkNetworkNamespace() error {
	file, err := os.Open("/proc/thread-self/ns/net")
	if err != nil {
		return err
	}
	defer file.Close()

	var id uint64
	raw, err := file.SyscallConn()
	if err != nil {
		return err
	}
	var ioctlErr error
	err = raw.Control(func(fd uintptr) {
		id, ioctlErr = unix.IoctlGetUint64(int(fd), unix.NS_GET_ID)
	})
	if err != nil {
		return err
	}
	if ioctlErr != nil {
		return os.NewSyscallError("ioctl NS_GET_ID", ioctlErr)
	}
	if id != initialNetworkID {
		return os.ErrInvalid
	}
	return nil
}

func lookupFamily(deadline time.Time) (uint16, error) {
	conn, err := netlink.Open(socket.Generic, netlink.Options{})
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	if err := conn.SetDeadline(deadline); err != nil {
		return 0, err
	}
	family, err := conn.LookupFamily(unix.TASKSTATS_GENL_NAME)
	if err != nil {
		return 0, err
	}
	return family.ID, nil
}

func send(conn *socket.Conn, message netlink.Message) error {
	data, err := netlink.MarshalMessages([]netlink.Message{message})
	if err != nil {
		return err
	}
	_, err = conn.Send(data, socket.NetlinkAddress{})
	return err
}

func (l *Listener) receive() ([]netlink.Message, int, error) {
	datagram, err := l.conn.Receive(l.buffer, 0)
	if err != nil {
		return nil, 0, err
	}
	address, ok := datagram.From.(socket.NetlinkAddress)
	if !ok || address != (socket.NetlinkAddress{}) {
		return nil, 0, netlink.ErrUnexpectedReply
	}
	if datagram.Flags&socket.Truncated != 0 {
		return nil, 0, netlink.ErrTruncated
	}

	messages, err := netlink.UnmarshalMessages(l.buffer[:datagram.N])
	return messages, datagram.N, err
}
