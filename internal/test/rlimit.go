//go:build linux

package test

import (
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/testenv"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// LimitProcess reexecutes the named test so resource-limit changes affect only
// that bounded child. It reports whether the caller is in the child.
func LimitProcess(t *testing.T) bool {
	t.Helper()
	const marker = "resource-limits-isolated"
	if os.Args[len(os.Args)-1] == marker {
		return true
	}

	ctx, command := Command(t, t.Name(), "-test.v", "--", marker)
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err())
	require.NoError(t, err, "%s", output)
	return false
}

// NativeOpenFileLimits independently observes the current process's descriptor limits.
func NativeOpenFileLimits(t *testing.T) (soft, hard uint64) {
	t.Helper()

	var limits unix.Rlimit
	require.NoError(t, unix.Getrlimit(unix.RLIMIT_NOFILE, &limits))
	return limits.Cur, limits.Max
}

// RequirePrivilegedResourceLimits selects the isolated hard-limit raise.
func RequirePrivilegedResourceLimits(t *testing.T) {
	t.Helper()
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != "rlimit" {
		t.Skip("privileged hard-limit raises require profile=rlimit")
	}

	report, err := testenv.Check(options)
	require.NoError(t, err)
	if report.Skip != "" {
		t.Skip(report.Skip)
	}
}
