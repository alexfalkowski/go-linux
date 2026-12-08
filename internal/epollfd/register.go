//go:build linux

// Package epollfd connects module-owned descriptors to an explicit epoll set.
package epollfd

import "os"

// Register borrows fd until the poller has duplicated it. The source owner
// must keep fd live throughout the call.
func Register[E, R any](p poller[E, R], fd int, interests E) (*R, error) {
	return p.register(fd, interests)
}

// Registrar is embedded privately by the poller. Its unexported method keeps
// descriptor registration available to facilities without exposing it to callers.
type Registrar[E, R any] func(fd int, interests E) (*R, error)

func (add Registrar[E, R]) register(fd int, interests E) (*R, error) {
	if add == nil {
		return nil, os.ErrInvalid
	}

	return add(fd, interests)
}

type poller[E, R any] interface {
	register(fd int, interests E) (*R, error)
}
