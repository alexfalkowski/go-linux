//go:build linux

package test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// FanotifyNamespace reexecutes a test in a private mount namespace while
// retaining initial-user-namespace capabilities. Unlike MountNamespace, it
// cannot obtain the required fanotify privilege through a new user namespace.
// Only profile=namespaces selects these tests; required=true forbids skips.
func FanotifyNamespace(t *testing.T) bool {
	t.Helper()
	const prefix = "fanotify-isolated="
	if argument := os.Args[len(os.Args)-1]; strings.HasPrefix(argument, prefix) {
		current, err := os.Readlink("/proc/self/ns/mnt")
		require.NoError(t, err)
		require.NotEqual(t, strings.TrimPrefix(argument, prefix), current)
		require.NoError(t, unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""))
		t.Cleanup(func() {
			if !t.Failed() {
				t.Log("verified isolated fanotify operations")
			}
		})
		return true
	}

	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != "namespaces" {
		t.Skip("fanotify descriptor integration requires profile=namespaces and initial-user-namespace CAP_SYS_ADMIN")
	}
	fanotifyPrivilege(t, options)
	before, err := os.Readlink("/proc/self/ns/mnt")
	require.NoError(t, err)
	ctx, command := Command(t, t.Name(), "-test.v", "--", prefix+before)
	command.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNS}
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err(), "isolated fanotify test exceeded its time bound")
	unavailable := errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.ENOSPC)
	if unavailable {
		require.False(t, options.Required(), "mount namespace prerequisite: %v", err)
		t.Skipf("fanotify isolation requires permitted clone(mount): %v", err)
	}
	require.NoError(t, err, "isolated fanotify test: %s", output)
	require.Contains(t, string(output), "verified isolated fanotify operations")
	after, err := os.Readlink("/proc/self/ns/mnt")
	require.NoError(t, err)
	require.Equal(t, before, after, "parent mount namespace must remain unchanged")
	t.Log(string(output))
	return false
}

// FanotifyRecord independently encodes a Linux metadata version 3 fixture.
// The caller owns any nonnegative fd placed into it until the decoder consumes
// the record. No production parser may be exposed merely to accept these bytes.
func FanotifyRecord(fd, pid int32, mask uint64, info []byte) []byte {
	record := make([]byte, 24+len(info))
	binary.NativeEndian.PutUint32(record[:4], uint32(len(record))) //nolint:gosec // Test records are bounded by their allocated slice.
	record[4] = 3
	binary.NativeEndian.PutUint16(record[6:8], 24)
	binary.NativeEndian.PutUint64(record[8:16], mask)
	binary.NativeEndian.PutUint32(record[16:20], uint32(fd))  //nolint:gosec // Preserve the signed Linux field bits.
	binary.NativeEndian.PutUint32(record[20:24], uint32(pid)) //nolint:gosec // Preserve the signed Linux field bits.
	copy(record[24:], info)
	return record
}

// FanotifyExtendedRecord adds a metadata extension to a version 3 fixture.
func FanotifyExtendedRecord(fd, pid int32, mask uint64, metadata, info []byte) []byte {
	record := FanotifyRecord(fd, pid, mask, metadata)
	binary.NativeEndian.PutUint16(record[6:8], uint16(len(record))) //nolint:gosec // The fixture has a small fixed-size extension.
	record = append(record, info...)
	binary.NativeEndian.PutUint32(record[:4], uint32(len(record))) //nolint:gosec // The fixture contains a single bounded record.
	return record
}

// MalformedFanotifyRecord is one independently encoded decoder fixture.
type MalformedFanotifyRecord struct {
	// Err is the expected error when decoding the record.
	Err error
	// Name describes the malformed field or framing.
	Name string
	// Record contains the malformed bytes without live descriptors.
	Record []byte
}

// MalformedFanotifyRecords prepares framing and validation cases that own no
// live descriptors. A test can prepend a valid record to check batch cleanup.
func MalformedFanotifyRecords() []MalformedFanotifyRecord {
	valid := FanotifyRecord(-1, 0, unix.FAN_Q_OVERFLOW, []byte{99, 0, 4, 0})
	shortLength := bytes.Clone(valid)
	binary.NativeEndian.PutUint32(shortLength[:4], 1)
	longLength := bytes.Clone(valid)
	binary.NativeEndian.PutUint32(longLength[:4], 1000)

	shortMetadata := bytes.Clone(valid)
	binary.NativeEndian.PutUint16(shortMetadata[6:8], 23)
	longMetadata := bytes.Clone(valid)
	binary.NativeEndian.PutUint16(longMetadata[6:8], 99)
	wrongVersion := bytes.Clone(valid)
	wrongVersion[4]++

	return []MalformedFanotifyRecord{
		{Name: "short record", Err: os.ErrInvalid, Record: valid[:23]},
		{Name: "short length", Err: os.ErrInvalid, Record: shortLength},
		{Name: "long length", Err: os.ErrInvalid, Record: longLength},
		{Name: "short metadata", Err: os.ErrInvalid, Record: shortMetadata},
		{Name: "long metadata", Err: os.ErrInvalid, Record: longMetadata},
		{Name: "wrong version", Err: ErrProtocol, Record: wrongVersion},
		{Name: "short info", Err: os.ErrInvalid, Record: FanotifyRecord(-1, 0, unix.FAN_Q_OVERFLOW, []byte{1, 0, 3})},
		{Name: "zero info length", Err: os.ErrInvalid, Record: FanotifyRecord(-1, 0, unix.FAN_Q_OVERFLOW, []byte{99, 0, 0, 0})},
		{Name: "oversized info", Err: os.ErrInvalid, Record: FanotifyRecord(-1, 0, unix.FAN_Q_OVERFLOW, []byte{99, 0, 255, 255})},
		{Name: "invalid descriptor", Err: os.ErrInvalid, Record: FanotifyRecord(-2, 0, unix.FAN_Q_OVERFLOW, []byte{99, 0, 4, 0})},
		{Name: "missing file", Err: os.ErrInvalid, Record: FanotifyRecord(-1, 0, unix.FAN_OPEN, []byte{99, 0, 4, 0})},
		{Name: "permission without file", Err: os.ErrInvalid, Record: FanotifyRecord(-1, 0, unix.FAN_Q_OVERFLOW|unix.FAN_OPEN_PERM, []byte{99, 0, 4, 0})},
	}
}

// FanotifyWithoutDescriptors copies a fuzz input and sets FAN_NOFD in every
// reachable metadata header so the decoder can never acquire a live file.
func FanotifyWithoutDescriptors(p []byte) []byte {
	p = bytes.Clone(p)
	for tail := p; len(tail) >= 24; {
		binary.NativeEndian.PutUint32(tail[16:20], ^uint32(0))
		length := uint64(binary.NativeEndian.Uint32(tail[:4]))
		if length < 24 || length > uint64(len(tail)) {
			break
		}

		tail = tail[int(length):] //nolint:gosec // Bounded by len(tail) above.
	}
	return p
}

// FanotifyResponse decodes one native fanotify permission response.
func FanotifyResponse(record []byte) (uint32, uint32) {
	fd := binary.NativeEndian.Uint32(record[:4])
	decision := binary.NativeEndian.Uint32(record[4:])
	return fd, decision
}

func fanotifyPrivilege(t *testing.T, options testenv.Options) {
	t.Helper()
	status, err := os.ReadFile("/proc/self/status")
	require.NoError(t, err)
	var effective uint64
	for line := range strings.SplitSeq(string(status), "\n") {
		if value, ok := strings.CutPrefix(line, "CapEff:"); ok {
			effective, err = strconv.ParseUint(strings.TrimSpace(value), 16, 64)
			require.NoError(t, err)
		}
	}
	if effective&(1<<unix.CAP_SYS_ADMIN) == 0 {
		reason := "fanotify descriptor mode requires initial-user-namespace CAP_SYS_ADMIN; observed CapEff lacks CAP_SYS_ADMIN"
		require.False(t, options.Required(), reason)
		t.Skip(reason)
	}
}
