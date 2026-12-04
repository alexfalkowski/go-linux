//go:build linux

package testenv_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v2/cgroup"
	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/internal/testenv"
	"github.com/stretchr/testify/require"
)

func TestBPFProfileRejectsFrozenDelegation(t *testing.T) {
	group, path := test.BPFGroup(t)
	require.NoError(t, group.Freeze())
	t.Cleanup(func() { require.NoError(t, group.Thaw()) })
	require.Eventually(t, func() bool { return test.Value(t, group.Events).Frozen }, 5*time.Second, 10*time.Millisecond)

	report, err := testenv.Check(testenv.Options{Profile: "bpf", Delegation: path, Prerequisites: testenv.FailUnavailable})
	require.ErrorContains(t, err, "frozen")
	require.Contains(t, report.BPFProbe, "frozen")
	require.False(t, test.Value(t, group.Events).Populated)
}

func TestBPFProbeReapsFrozenChildAtDeadline(t *testing.T) {
	group, path := test.BPFGroup(t)
	watcher := test.CgroupWatcher(t, group)

	// Keep the probe child alive after placement so the test can freeze it.
	directory := t.TempDir()
	const child = "#!/bin/sh\nexec sleep 30\n"
	require.NoError(t, os.WriteFile(filepath.Join(directory, "cat"), []byte(child), 0o700)) //nolint:gosec // Only the test owner can execute the private probe fixture.
	t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))

	done := make(chan struct{})
	var probeErr error
	go func() {
		_, probeErr = testenv.Check(testenv.Options{Profile: "bpf", Delegation: path, Prerequisites: testenv.FailUnavailable})
		close(done)
	}()
	t.Cleanup(func() {
		require.NoError(t, group.Thaw())
		if t.Failed() {
			require.NoError(t, group.Kill())
		}
		test.Receive(t, done)
	})

	var events cgroup.Event
	for !events.Populated {
		events = test.Value(t, watcher.Read)
	}
	require.NoError(t, group.Freeze())
	for !events.Frozen {
		events = test.Value(t, watcher.Read)
	}
	require.True(t, events.Populated, "the child must still be present when freezing completes")

	select {
	case <-done:
		require.ErrorIs(t, probeErr, context.DeadlineExceeded)
	case <-time.After(10 * time.Second):
		require.FailNow(t, "the probe did not reap the frozen child at its deadline")
	}
	require.False(t, test.Value(t, group.Events).Populated)
}

func TestBPFProfileRequiresExplicitDelegation(t *testing.T) {
	options := testenv.Options{Profile: "bpf"}

	optional, err := testenv.Check(options)
	require.NoError(t, err)
	require.Contains(t, optional.Skip, "requires delegation=")

	options.Prerequisites = testenv.FailUnavailable
	required, err := testenv.Check(options)
	require.ErrorContains(t, err, "requires delegation=")
	require.Empty(t, required.Skip)
}
