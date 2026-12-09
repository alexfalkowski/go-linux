//go:build linux

package testenv //nolint:testpackage // The public preflight can observe only the running kernel release.

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestKernelReleaseMatchesOnlyTheStablePin(t *testing.T) {
	version, _, _ := strings.Cut(kernel, "\n")

	require.NoError(t, checkKernel(version))
	require.NoError(t, checkKernel(version+"-generic"))
	require.NoError(t, checkKernel(version+"+local"))

	require.Error(t, checkKernel(version+"0"))
	require.Error(t, checkKernel(version+"-rc1"))
	require.Error(t, checkKernel(""))
}

func TestHostedRunnerAcceptsItsKernelAndRequiresItsArchitecture(t *testing.T) {
	report := Report{Kernel: "7.0.0-1016-aws", Machine: "aarch64", Architecture: "arm64"}
	require.NoError(t, checkRunner(report, Options{Architecture: "arm64", Kernel: ObserveHostKernel}))
	require.Error(t, checkRunner(report, Options{Architecture: "amd64", Kernel: ObserveHostKernel}))
	require.Error(t, checkRunner(report, Options{Architecture: "arm64", Kernel: RequirePinnedKernel}))
}
