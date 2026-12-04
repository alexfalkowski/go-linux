//go:build linux

// Package bpffixture supplies compiled little-endian BPF programs for the
// isolated verification lane on amd64 and arm64.
package bpffixture

import (
	"bytes"
	_ "embed"
)

//go:generate clang -target bpfel -O2 -g -fdebug-compilation-dir=. -c accounting.c -o accounting.elf
//go:generate clang -target bpfel -O2 -g -fdebug-compilation-dir=. -DREJECTED -c accounting.c -o rejected.elf
//go:generate clang -target bpfel -O2 -g -fdebug-compilation-dir=. -DPINNED -c accounting.c -o pinned.elf
//go:generate clang -target bpfel -O2 -g -fdebug-compilation-dir=. -c globals.c -o globals.elf

//go:embed accounting.elf
var accounting []byte

//go:embed rejected.elf
var rejected []byte

//go:embed pinned.elf
var pinned []byte

//go:embed globals.elf
var globals []byte

// Accounting returns an ELF with two cgroup programs and four map layouts.
func Accounting() *bytes.Reader {
	return bytes.NewReader(accounting)
}

// Rejected returns an ELF with valid maps and a program the verifier rejects.
func Rejected() *bytes.Reader {
	return bytes.NewReader(rejected)
}

// Pinned returns an ELF that requests automatic pinning.
func Pinned() *bytes.Reader {
	return bytes.NewReader(pinned)
}

// Globals returns an ELF with public variables in .data, .bss, and .rodata.
func Globals() *bytes.Reader {
	return bytes.NewReader(globals)
}
