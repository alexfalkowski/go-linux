//go:build linux

package cgroup

import (
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

// Start starts cmd with its initial task in g. Linux checks delegation,
// hierarchy constraints, and task admission at creation. Later migration and
// hierarchy changes remain possible. The caller configures cmd, gives Start
// exclusive access to it during startup, and calls cmd.Wait on success.
// Startup waits for exec and can block while the target is frozen.
//
// A nil command or an existing clone-into-cgroup request matches os.ErrInvalid.
// If validation or group acquisition fails, cmd.Start is never called and any
// prepared pipes remain with cmd and its caller. Once startup is attempted,
// cmd.Start handles failure cleanup and returns its ordinary errors. Start
// restores the caller's SysProcAttr pointer on every return.
func (g *Group) Start(cmd *exec.Cmd) error {
	if cmd == nil {
		return os.ErrInvalid
	}

	original := cmd.SysProcAttr
	var startup syscall.SysProcAttr
	if original != nil {
		placementRequested := original.UseCgroupFD || uint64(original.Cloneflags)&unix.CLONE_INTO_CGROUP != 0
		if placementRequested {
			return os.ErrInvalid
		}

		startup = *original
	}

	var startErr error
	err := g.control("start", cmd.Path, func(fd int) error {
		startup.UseCgroupFD = true
		startup.CgroupFD = fd
		cmd.SysProcAttr = &startup
		defer func() {
			cmd.SysProcAttr = original
		}()

		// Keep the command-start error separate from the group lifetime error.
		startErr = cmd.Start()
		return nil
	})
	if err != nil {
		return err
	}
	return startErr
}
