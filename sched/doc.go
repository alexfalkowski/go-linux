//go:build linux

// Package sched inspects and sets CPU affinity for Linux threads.
//
// To pin work to selected CPUs, run it synchronously on a dedicated goroutine
// that calls [runtime.LockOSThread] before changing affinity and remains locked
// until it exits. A single affinity query observes the thread that executed it.
// Use [ThreadID] to address a specific live thread.
package sched
