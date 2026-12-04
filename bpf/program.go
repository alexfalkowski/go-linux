//go:build linux

package bpf

import (
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/alexfalkowski/go-linux/v2/cgroup"
	"github.com/alexfalkowski/go-linux/v2/internal/cgroupfd"
	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/link"
)

// Direction selects a cgroup socket-buffer hook.
type Direction uint8

// Ingress observes packets received by sockets in the target cgroup.
const Ingress Direction = 1

// Egress observes packets sent by sockets in the target cgroup.
const Egress Direction = 2

// Program owns an acquired kernel program reference. Its methods are safe
// concurrently. Do not copy it after first use. Its zero value owns nothing
// and returns os.ErrInvalid. Valid operations after Close return os.ErrClosed.
type Program struct {
	program *ebpf.Program
	mu      sync.Mutex
	closed  bool
}

// AttachCgroup creates a link for a cgroup socket-buffer program. The group
// and program are borrowed and stay caller-owned on success or failure. A
// successful link owns its attachment independently of both handles. Linux
// checks hook compatibility and permissions against the captured cgroup.
func (p *Program) AttachCgroup(group *cgroup.Group, direction Direction) (*Link, error) {
	var attach ebpf.AttachType
	switch direction {
	case Ingress:
		attach = ebpf.AttachCGroupInetIngress
	case Egress:
		attach = ebpf.AttachCGroupInetEgress
	default:
		return nil, os.ErrInvalid
	}
	if group == nil {
		return nil, os.ErrInvalid
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	if err := p.state(); err != nil {
		return nil, err
	}
	if p.program.Type() != ebpf.CGroupSKB {
		return nil, fmt.Errorf("attach requires a cgroup socket-buffer program: %w", os.ErrInvalid)
	}
	conn, err := (*cgroupfd.Handle)(group).File().SyscallConn()
	if err != nil {
		return nil, err
	}
	var attached *link.RawLink
	var attachErr error
	err = conn.Control(func(fd uintptr) {
		attached, attachErr = link.AttachRawLink(link.RawLinkOptions{
			Target: int(fd), Program: p.program, Attach: attach,
		})
	})
	if err != nil {
		return nil, os.ErrClosed
	}
	if attachErr != nil {
		return nil, fmt.Errorf("attach cgroup program: %w", attachErr)
	}
	return &Link{link: attached}, nil
}

// Close releases the program reference. Any existing links remain active.
func (p *Program) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if err := p.state(); err != nil {
		return err
	}
	err := p.program.Close()
	p.program = nil
	p.closed = true
	return err
}

func (p *Program) state() error {
	if p.closed {
		return os.ErrClosed
	}
	if p.program == nil {
		return os.ErrInvalid
	}
	return nil
}

// Link owns a kernel attachment. Close is safe concurrently. Do not copy it
// after first use. Its zero value owns nothing and returns os.ErrInvalid.
type Link struct {
	link   *link.RawLink
	mu     sync.Mutex
	closed bool
}

// Close detaches the program even if another owner holds the link. An
// invocation already in flight may finish. Close releases the local reference
// even if detachment fails. Subsequent Close calls return os.ErrClosed.
func (l *Link) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.closed {
		return os.ErrClosed
	}
	if l.link == nil {
		return os.ErrInvalid
	}
	detachErr := l.link.Detach()
	closeErr := l.link.Close()
	l.link = nil
	l.closed = true
	return errors.Join(detachErr, closeErr)
}
