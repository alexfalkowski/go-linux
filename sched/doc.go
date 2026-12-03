//go:build linux

// Package sched manages Linux thread CPU affinity, CPU scheduling, and block
// I/O priority. Block I/O priority also supports explicit process groups.
//
// To pin work to selected CPUs, run it synchronously on a dedicated goroutine
// that calls [runtime.LockOSThread] before changing thread settings and remains
// locked until it exits. Use [ThreadID] to address a specific live thread.
package sched
