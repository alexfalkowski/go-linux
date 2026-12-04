//go:build linux

package bpf_test

import (
	"os"
	"strings"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/bpf"
	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/internal/test/bpffixture"
	"github.com/stretchr/testify/require"
)

func TestLoadRejectsInvalidELF(t *testing.T) {
	collection, err := bpf.Load(strings.NewReader("not a BPF object"))
	require.ErrorContains(t, err, "read BPF ELF")
	require.Nil(t, collection)
}

func TestLoadRejectsAutomaticPinning(t *testing.T) {
	collection, err := bpf.Load(bpffixture.Pinned())
	require.ErrorIs(t, err, os.ErrInvalid)
	require.ErrorContains(t, err, "packets")
	require.Nil(t, collection)
}

func TestLoadRetainsVerifierFailureAndReleasesResources(t *testing.T) {
	test.RequireBPF(t)
	before := test.BPFDescriptors(t)

	collection, err := bpf.Load(bpffixture.Rejected())
	require.ErrorIs(t, err, test.ErrPermissionDenied)
	require.Nil(t, collection)
	var verifier *bpf.VerifierError
	require.ErrorAs(t, err, &verifier)
	require.Contains(t, strings.Join(verifier.Log(), "\n"), "invalid mem access")
	require.Equal(t, before, test.BPFDescriptors(t))
}

func TestLoadPreservesGlobalDataWithoutUserspaceMappings(t *testing.T) {
	test.RequireBPF(t)
	before := test.BPFMappingCount(t)

	collection, err := bpf.Load(bpffixture.Globals())
	require.NoError(t, err)
	test.Cleanup(t, collection)
	require.Equal(t, before, test.BPFMappingCount(t))

	for section, initial := range map[string]uint32{".data": 37, ".bss": 0, ".rodata": 64} {
		m, err := collection.Map(section)
		require.NoError(t, err)
		test.Cleanup(t, m)

		value, err := m.Lookup(word(0))
		require.NoError(t, err)
		require.Equal(t, word(initial), value, "initial bytes in %s", section)
	}
}

func TestCollectionAcquiresIndependentOwners(t *testing.T) {
	collection := test.LoadBPF(t)
	first, err := collection.Map("plain_hash")
	require.NoError(t, err)
	test.Cleanup(t, first)
	second, err := collection.Map("plain_hash")
	require.NoError(t, err)
	test.Cleanup(t, second)

	require.NoError(t, collection.Close())
	require.NoError(t, first.Update(word(1), word(2), bpf.Insert))
	require.NoError(t, first.Close())

	value, err := second.Lookup(word(1))
	require.NoError(t, err)
	require.Equal(t, word(2), value)
	_, err = collection.Map("plain_hash")
	require.ErrorIs(t, err, os.ErrClosed)
}

func TestCollectionReportsMissingSymbols(t *testing.T) {
	collection := test.LoadBPF(t)

	program, err := collection.Program("missing_program")
	require.ErrorIs(t, err, os.ErrNotExist)
	require.Nil(t, program)
	m, err := collection.Map("missing_map")
	require.ErrorIs(t, err, os.ErrNotExist)
	require.Nil(t, m)
}

func TestZeroResourcesOwnNothing(t *testing.T) {
	var collection bpf.Collection
	var program bpf.Program
	var m bpf.Map
	var link bpf.Link

	require.ErrorIs(t, collection.Close(), os.ErrInvalid)
	require.ErrorIs(t, program.Close(), os.ErrInvalid)
	require.ErrorIs(t, m.Close(), os.ErrInvalid)
	require.ErrorIs(t, link.Close(), os.ErrInvalid)
}
