//go:build linux

// Package perf measures Linux workloads using performance counters, event
// groups, and sampling streams. Counters return raw observations with event IDs
// and scheduling times. Samplers return whole records from a bounded ring.
// OpenRegisterSampler also requests SIMD registers from a compatible PMU.
package perf
