//go:build linux

// Package bpf loads compiled Linux eBPF objects and owns their collections,
// programs, maps, and attachments. Applications supply the ELF, map layouts,
// and program policy. Support for a particular program also depends on the
// kernel configuration and the caller's privileges.
package bpf
