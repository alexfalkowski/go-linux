//go:build linux

// Package epoll provides explicit Linux readiness sets for standard files and
// typed facility registrations. It requires permitted epoll, eventfd, and
// descriptor duplication operations. Ordinary use needs no extra capabilities.
//
// New creates a Poller. Poller.Add borrows an os.File and returns an owned
// Registration with an independent descriptor lifetime. Wait returns readiness
// with stable registration identities. Registrations support level-triggered,
// edge-triggered, and one-shot notifications. Readiness is advisory: coordinate
// competing I/O and do not assume an event reserves data or buffer space.
//
// Close registrations to remove them, and close the poller to release all
// remaining registrations and interrupt every pending Wait. Wait uses a kernel
// wait that can occupy an OS thread; it does not replace Go's network poller.
// File I/O and its deadlines remain the caller's responsibility. No raw
// descriptors, callbacks, or underlying files are exposed.
// Event counters, timers, and pidfd process handles join a poller through
// their own Register methods.
package epoll
