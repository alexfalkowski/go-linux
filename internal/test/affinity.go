//go:build linux

package test

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/cgroup"
	"github.com/alexfalkowski/go-linux/v2/internal/testenv"
	"github.com/stretchr/testify/require"
)

// UnavailableAffinityCPU is larger than the Linux 7.0 maximum CPU ID on amd64
// and arm64 (arch/x86/Kconfig and arch/arm64/Kconfig).
const UnavailableAffinityCPU = 65535

// AffinityProcess runs the test in a bounded child so any changed masks stay
// within the child. It returns true there. Only the parent can skip a test
// when its permitted CPU set is smaller than the fixture requires.
func AffinityProcess(t *testing.T, minimumCPUs int) bool {
	t.Helper()
	const marker = "affinity-isolated"
	if os.Args[len(os.Args)-1] == marker {
		return true
	}

	if len(allowedCPUs(t, "/proc/thread-self/status")) < minimumCPUs {
		options, err := testenv.FromEnvironment()
		require.NoError(t, err)
		require.False(t, options.Required(), "affinity fixture needs at least %d eligible CPUs", minimumCPUs)
		t.Skipf("affinity fixture needs at least %d eligible CPUs", minimumCPUs)
	}

	ctx, command := Command(t, t.Name(), "-test.v", "--", marker)
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err(), "affinity scenario exceeded its time bound")
	require.NoError(t, err, "%s", output)
	t.Log(string(output))
	return false
}

// ThreadAffinity reports the thread's allowed CPUs that are online.
func ThreadAffinity(t *testing.T, threadID int) []int {
	t.Helper()
	return allowedCPUs(t, "/proc/self/task/"+strconv.Itoa(threadID)+"/status")
}

func allowedCPUs(t *testing.T, path string) []int {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)

	// The stored procfs mask can include offline CPUs in the root cpuset.
	onlineList, err := os.ReadFile("/sys/devices/system/cpu/online")
	require.NoError(t, err)
	online := cpuIDs(t, onlineList)

	for line := range strings.SplitSeq(string(data), "\n") {
		list, found := strings.CutPrefix(line, "Cpus_allowed_list:")
		if !found {
			continue
		}

		var cpus []int
		for _, cpu := range cpuIDs(t, []byte(list)) {
			if _, found := slices.BinarySearch(online, cpu); found {
				cpus = append(cpus, cpu)
			}
		}
		return cpus
	}

	require.FailNow(t, "procfs status did not report Cpus_allowed_list", path)
	return nil
}

func cpuIDs(t *testing.T, list []byte) []int {
	t.Helper()
	var ranges cgroup.IDSet
	require.NoError(t, ranges.UnmarshalText(list))

	var cpus []int
	for _, interval := range ranges {
		for cpu := int(interval.First); cpu <= int(interval.Last); cpu++ {
			cpus = append(cpus, cpu)
		}
	}
	return cpus
}
