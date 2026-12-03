//go:build linux

// Package rlimit queries and changes Linux process resource limits.
//
// Limits apply across all threads in the process and are inherited across
// fork and retained across exec. Use os/exec for process startup and have a
// cooperating child wait for the supervisor or set its own limits before
// starting the workload.
package rlimit
