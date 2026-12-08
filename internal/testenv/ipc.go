//go:build linux

package testenv

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/alexfalkowski/go-linux/v2/capability"
)

// IPCNamespaceSysProcAttr configures a child in a private IPC namespace. If
// the caller lacks CAP_SYS_ADMIN, it also creates a user namespace with the
// invoking UID and GID mapped to root.
func IPCNamespaceSysProcAttr() (*syscall.SysProcAttr, error) {
	sets, err := capability.Current()
	if err != nil {
		return nil, err
	}
	if sets.Effective&capability.SysAdmin != 0 {
		return &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWIPC}, nil
	}

	return &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWIPC,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
	}, nil
}

func checkIPCNamespace(report Report, options Options) (Report, error) {
	attributes, err := IPCNamespaceSysProcAttr()
	if err != nil {
		return report, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "true")
	command.SysProcAttr = attributes
	err = command.Run()
	if err == nil {
		report.NamespaceProbe = "available"
		return report, nil
	}

	report.NamespaceProbe = "error"
	report.NamespaceError = err.Error()
	if !namespaceUnavailable(err) {
		return report, fmt.Errorf("IPC namespace prerequisite probe: %w", err)
	}

	report.NamespaceProbe = "unavailable"
	operation := "profile=ipc operation=clone(ipc); prerequisite=permitted IPC namespaces and quota"
	if attributes.Cloneflags&syscall.CLONE_NEWUSER != 0 {
		operation = "profile=ipc operation=clone(user,ipc)+uid/gid-mapping; prerequisite=permitted namespaces, mappings, and quota"
	}
	if options.Required() {
		return report, fmt.Errorf("required %s: %w", operation, err)
	}

	report.Skip = fmt.Sprintf("%s: %v", operation, err)
	return report, nil
}
