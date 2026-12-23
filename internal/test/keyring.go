//go:build linux

package test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/alexfalkowski/go-linux/v7/keyring"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// AddKeySyscall identifies key creation for prerequisite denial tests.
const AddKeySyscall = unix.SYS_ADD_KEY

// KeyctlSyscall identifies key control operations for session quota tests.
const KeyctlSyscall = unix.SYS_KEYCTL

// KeyringProcess reexecutes the selected test in a bounded child. The child
// uses a locked thread so its keyring credential changes stay isolated.
func KeyringProcess(t *testing.T) bool {
	t.Helper()
	return keyringProcess(t, "keyring")
}

// RequestKeyProcess selects the bounded child for the controlled helper suite.
func RequestKeyProcess(t *testing.T) bool {
	t.Helper()
	return keyringProcess(t, "request-key")
}

// RunKeyringChild runs the current test in a bounded child and propagates its
// top-level skip. A failing cleanup or a timeout takes precedence over a skip.
func RunKeyringChild(t *testing.T, arguments ...string) {
	t.Helper()
	args := append([]string{"-test.v", "--"}, arguments...)
	ctx, command := Command(t, t.Name(), args...)
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err(), "%s", output)
	require.NoError(t, err, "%s", output)
	if bytes.Contains(output, []byte("\n--- SKIP: "+t.Name()+" (")) {
		options, err := testenv.FromEnvironment()
		require.NoError(t, err)
		require.False(t, options.Required(), "%s", output)
		t.Skip(string(output))
	}
	t.Log(string(output))
}

// RequireKeyQuota checks a single key allocation, link, or payload growth.
// Exhausted quota skips an optional fixture even after its probe succeeded.
func RequireKeyQuota(t *testing.T, err error) {
	t.Helper()
	SkipKeyQuota(t, err)
	require.NoError(t, err)
}

// SkipKeyQuota skips an optional fixture when a key allocation exhausts quota.
// Otherwise the caller checks the operation's expected outcome.
func SkipKeyQuota(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, unix.EDQUOT) {
		return
	}

	options, settingsErr := testenv.FromEnvironment()
	require.NoError(t, settingsErr)
	if !options.Required() {
		t.Skipf("keyring fixture exhausted key quota: %v", err)
	}
}

// RequireKeyLinkRestricted checks the deny-all restriction on a link or move.
// Linux can charge link quota before checking the destination's restriction.
func RequireKeyLinkRestricted(t *testing.T, err error) {
	t.Helper()
	if errors.Is(err, unix.EDQUOT) {
		RequireKeyQuota(t, err)
	}
	require.ErrorIs(t, err, unix.EPERM)
}

// NativeKernelRing checks the named Linux 7.4 keyring independently of the
// public selectors. Kernel configuration and search permission vary by host.
func NativeKernelRing(t *testing.T, name string) (keyring.RingID, error) {
	t.Helper()
	selectors := map[string]int{".bpf": -9, ".dm-verity": -10, ".fs-verity": -11}
	selector, ok := selectors[name]
	require.True(t, ok)
	id, err := unix.KeyctlGetKeyringID(selector, false)
	if err != nil {
		require.True(t, errors.Is(err, unix.ENOKEY) || errors.Is(err, unix.EACCES), "lookup of %s: %v", name, err)
		return 0, err
	}
	require.Positive(t, id)
	return keyring.RingID(id), nil //nolint:gosec // Linux key_serial_t is signed 32-bit.
}

// NativeSessionRing observes the calling thread's session lookup.
func NativeSessionRing(t *testing.T) keyring.RingID {
	t.Helper()
	id, err := unix.KeyctlGetKeyringID(unix.KEY_SPEC_SESSION_KEYRING, false)
	require.NoError(t, err)
	return keyring.RingID(id) //nolint:gosec // Linux key_serial_t is signed 32-bit.
}

// NativeKeyringLinks reads a test-owned ring's immediate kernel links.
func NativeKeyringLinks(t *testing.T, ring keyring.RingID) []keyring.KeyID {
	t.Helper()
	var payload [64]byte
	length, err := unix.KeyctlBuffer(unix.KEYCTL_READ, int(ring), payload[:], 0)
	require.NoError(t, err)
	require.LessOrEqual(t, length, len(payload))
	require.Zero(t, length%4)
	keys := make([]keyring.KeyID, 0, length/4)
	for offset := 0; offset < length; offset += 4 {
		keys = append(keys, keyring.KeyID(binary.NativeEndian.Uint32(payload[offset:]))) //nolint:gosec // Preserve the Linux serial bit pattern.
	}
	return keys
}

// NativeKeySecurityLabel observes the running security module's label for key.
func NativeKeySecurityLabel(t *testing.T, key keyring.KeyID) string {
	t.Helper()
	var buffer [4096]byte
	length, err := unix.KeyctlBuffer(unix.KEYCTL_GET_SECURITY, int(key), buffer[:], 0)
	require.NoError(t, err)
	require.Positive(t, length)
	require.LessOrEqual(t, length, len(buffer))
	require.Zero(t, buffer[length-1])
	return string(buffer[:length-1])
}

func keyringProcess(t *testing.T, profile string) bool {
	t.Helper()
	const marker = "private-keyring-child"
	if os.Args[len(os.Args)-1] == marker {
		RecordChildCoverage(t)
		LockThread()
		return true
	}

	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != profile && options.Profile != "request-key" {
		t.Skipf("live key operations require profile=%s", profile)
	}
	report, err := testenv.Check(options)
	require.NoError(t, err)
	if report.Skip != "" {
		t.Skip(report.Skip)
	}
	RunKeyringChild(t, marker)
	return false
}
