//go:build linux

// Package quota reads Linux filesystem project accounting. A caller-owned
// file identifies the filesystem, and a project ID selects the account.
package quota
