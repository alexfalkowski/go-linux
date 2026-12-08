//go:build linux

package test

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/stretchr/testify/require"
)

// RequireCurrentPIDNamespaceProcfs verifies that Go's UID/GID mapping writes
// and the fixture's namespace lookups can use caller-relative PIDs in /proc.
func RequireCurrentPIDNamespaceProcfs(t *testing.T) {
	t.Helper()
	status, err := os.ReadFile("/proc/self/status")
	require.NoError(t, err)
	_, field, found := strings.Cut(string(status), "\nNStgid:")
	require.True(t, found, "procfs status must report NStgid")
	value, _, _ := strings.Cut(field, "\n")
	require.Equal(t, []string{strconv.Itoa(os.Getpid())}, strings.Fields(value), "container supervisor requires /proc mounted for its active PID namespace")
}

// RunContainerSupervisor keeps the caller's cgroup credentials and creates a
// private network for the veth. Unavailable namespace startup skips only an
// optional run. Once started, every supervisor failure reaches the caller.
func RunContainerSupervisor(t *testing.T, command *exec.Cmd) ([]byte, error) {
	t.Helper()
	command.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNET}
	// Descendants can still hold the output pipe when the supervisor times out.
	command.WaitDelay = time.Second
	output, err := command.CombinedOutput()
	if command.Process == nil && namespaceStartUnavailable(err) {
		options, configErr := testenv.FromEnvironment()
		require.NoError(t, configErr)
		require.False(t, options.Required(), "container supervisor requires a private network namespace: %v", err)
		t.Skipf("container supervisor requires a private network namespace: %v", err)
	}
	return output, err
}

// IsolateContainerInit starts a mapped PID 1 with its own mount and network
// namespaces. The supervisor still owns cgroup placement and waiting.
func IsolateContainerInit(command *exec.Cmd) {
	attributes := MappedPIDNamespace()
	attributes.Cloneflags |= syscall.CLONE_NEWNS | syscall.CLONE_NEWNET
	command.SysProcAttr = attributes
}
