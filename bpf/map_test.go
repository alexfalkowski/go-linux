//go:build linux

package bpf_test

import (
	"encoding/binary"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/bpf"
	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/stretchr/testify/require"
)

func TestHashMapEnforcesUpdateModes(t *testing.T) {
	m := openMap(t, "plain_hash")
	key := word(1)

	require.ErrorIs(t, m.Update(key, word(3), bpf.Replace), test.ErrNotExist)
	require.NoError(t, m.Update(key, word(3), bpf.Insert))
	require.ErrorIs(t, m.Update(key, word(9), bpf.Insert), test.ErrExists)
	value, err := m.Lookup(key)
	require.NoError(t, err)
	require.Equal(t, word(3), value)

	require.NoError(t, m.Update(key, word(4), bpf.Replace))
	value, err = m.Lookup(key)
	require.NoError(t, err)
	require.Equal(t, word(4), value)

	require.NoError(t, m.Delete(key))
	_, err = m.Lookup(key)
	require.ErrorIs(t, err, test.ErrNotExist)
}

func TestArrayMapKeepsEverySlot(t *testing.T) {
	m := openMap(t, "plain_array")
	key := word(2)

	require.ErrorIs(t, m.Update(key, word(7), bpf.Insert), test.ErrExists)
	require.NoError(t, m.Update(key, word(7), bpf.Replace))
	require.ErrorIs(t, m.Delete(key), test.ErrInvalidArgument)

	value, err := m.Lookup(key)
	require.NoError(t, err)
	require.Equal(t, word(7), value)
}

func TestMapRejectsMismatchedRecordLayouts(t *testing.T) {
	m := openMap(t, "plain_hash")

	require.ErrorIs(t, m.Update([]byte{1}, word(2), bpf.Upsert), os.ErrInvalid)
	require.ErrorIs(t, m.Update(word(1), []byte{2}, bpf.Upsert), os.ErrInvalid)
	require.ErrorIs(t, m.Update(word(1), word(2), bpf.UpdateMode(3)), os.ErrInvalid)
	_, err := m.LookupPerCPU(word(1))
	require.ErrorIs(t, err, os.ErrInvalid)
}

func TestPerCPUHashPreservesEachUnpaddedSlot(t *testing.T) {
	m := openMap(t, "cpu_hash")
	layout, err := m.Layout()
	require.NoError(t, err)
	require.Equal(t, 4, layout.ValueSize, "exercise values smaller than the kernel's eight-byte stride")
	require.Positive(t, layout.CPUs)

	key := word(1)
	values := make([][]byte, layout.CPUs)
	for i := range values {
		values[i] = word(uint32(i + 1))
	}
	require.ErrorIs(t, m.UpdatePerCPU(key, values[:len(values)-1], bpf.Upsert), os.ErrInvalid)
	_, err = m.Lookup(key)
	require.ErrorIs(t, err, os.ErrInvalid)

	require.NoError(t, m.UpdatePerCPU(key, values, bpf.Insert))
	read, err := m.LookupPerCPU(key)
	require.NoError(t, err)
	require.Equal(t, values, read)

	require.NoError(t, m.Delete(key))
	_, err = m.LookupPerCPU(key)
	require.ErrorIs(t, err, test.ErrNotExist)
}

func TestMapKeysAreOwnedAndIterationCanRestart(t *testing.T) {
	m := openMap(t, "plain_hash")
	keys := []uint32{1, 2, 3}
	for _, key := range keys {
		require.NoError(t, m.Update(word(key), word(key+10), bpf.Upsert))
	}

	sequence := m.Keys()
	for key, err := range sequence {
		require.NoError(t, err)
		require.Contains(t, keys, binary.NativeEndian.Uint32(key))
		break
	}

	var listed []uint32
	for key, err := range sequence {
		require.NoError(t, err)
		listed = append(listed, binary.NativeEndian.Uint32(key))
		clear(key)
	}
	require.ElementsMatch(t, keys, listed)
}

func TestMapCloseTerminatesIteration(t *testing.T) {
	m := openMap(t, "plain_array")
	var observations int

	for key, err := range m.Keys() {
		observations++
		if observations == 1 {
			require.NoError(t, err)
			require.Len(t, key, 4)
			require.NoError(t, m.Close())
		} else {
			require.ErrorIs(t, err, os.ErrClosed)
			require.Nil(t, key)
		}
	}
	require.Equal(t, 2, observations)
}

func TestMapKeysBoundsRestartsDuringDeletion(t *testing.T) {
	m := openMap(t, "plain_hash")
	layout, err := m.Layout()
	require.NoError(t, err)
	next := uint32(1)
	require.NoError(t, m.Update(word(next), word(0), bpf.Insert))

	var visited uint32
	var terminal error
	for key, err := range m.Keys() {
		if err != nil {
			terminal = err
			break
		}
		visited++
		require.LessOrEqual(t, visited, layout.MaxEntries)
		require.NoError(t, m.Delete(key))
		next++
		require.NoError(t, m.Update(word(next), word(0), bpf.Insert))
	}

	require.Equal(t, layout.MaxEntries, visited)
	require.ErrorIs(t, terminal, test.ErrTryAgain)
}

func openMap(t *testing.T, name string) *bpf.Map {
	t.Helper()
	collection := test.LoadBPF(t)
	m, err := collection.Map(name)
	require.NoError(t, err)
	test.Cleanup(t, m)
	return m
}

func word(value uint32) []byte {
	return binary.NativeEndian.AppendUint32(nil, value)
}
