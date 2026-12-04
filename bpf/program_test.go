//go:build linux

package bpf_test

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/bpf"
	"github.com/alexfalkowski/go-linux/v2/cgroup"
	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/internal/test/bpffixture"
	"github.com/stretchr/testify/require"
)

func TestCollectionAcquisitionPreservesDescriptorLimit(t *testing.T) {
	const child = "bpf-acquisition-limit"
	if os.Args[len(os.Args)-1] != child {
		test.RequireBPF(t)
		ctx, command := test.Command(t, t.Name(), "--", child)
		output, err := command.CombinedOutput()
		require.NoError(t, ctx.Err())
		require.NoError(t, err, "%s", output)
		return
	}
	test.RecordChildCoverage(t)
	collection, err := bpf.Load(bpffixture.Accounting())
	require.NoError(t, err)
	test.Cleanup(t, collection)
	test.LockThread()
	test.DenyBPFObjectInfo(t)
	release := test.ExhaustDescriptors(t)

	program, err := collection.Program("incoming")
	test.NoResource(t, program, err, test.ErrTooManyOpenFiles)
	m, err := collection.Map("plain_hash")
	test.NoResource(t, m, err, test.ErrTooManyOpenFiles)

	release()
	m, err = collection.Map("plain_hash")
	require.NoError(t, err)
	require.NoError(t, m.Close())

	program, err = collection.Program("incoming")
	if err != nil {
		test.NoResource(t, program, err, test.ErrTooManyOpenFiles)
	} else {
		require.NoError(t, program.Close())
	}

	release() // A program can also hold a BTF descriptor.
	program, err = collection.Program("incoming")
	require.NoError(t, err)
	require.NoError(t, program.Close())
}

func TestCgroupLinksAccountForPrivateTrafficUntilClosed(t *testing.T) {
	if test.BPFPacketChild(t) {
		return
	}
	workload, path := test.BPFGroup(t)
	collection := test.LoadBPF(t)
	counters, err := collection.Map("packets")
	require.NoError(t, err)
	test.Cleanup(t, counters)
	incoming := acquireProgram(t, collection, "incoming")
	outgoing := acquireProgram(t, collection, "outgoing")
	require.NoError(t, collection.Close())

	alias := filepath.Join(t.TempDir(), "workload")
	require.NoError(t, os.Symlink(path, alias))
	group, err := cgroup.Open(alias)
	require.NoError(t, err)
	test.Cleanup(t, group)
	require.NoError(t, os.Remove(alias))

	before := test.Descriptors(t)
	ingress, err := incoming.AttachCgroup(group, bpf.Ingress)
	require.NoError(t, err, "attachment uses the captured group after its path disappears")
	test.Cleanup(t, ingress)
	test.HoldNewBPFLink(t, before)
	egress, err := outgoing.AttachCgroup(group, bpf.Egress)
	require.NoError(t, err)
	test.Cleanup(t, egress)
	require.NoError(t, incoming.Close())
	require.NoError(t, outgoing.Close())
	require.NoError(t, group.Close())

	test.RunBPFPacketChild(t, workload)
	require.EqualValues(t, 1, packetCount(t, counters, 0), "ingress counter")
	require.EqualValues(t, 1, packetCount(t, counters, 1), "egress counter")

	require.NoError(t, ingress.Close())
	require.NoError(t, egress.Close())
	test.RunBPFPacketChild(t, workload)
	require.EqualValues(t, 1, packetCount(t, counters, 0), "ingress stays detached")
	require.EqualValues(t, 1, packetCount(t, counters, 1), "egress stays detached")
}

func TestAttachToRemovedGroupPreservesKernelError(t *testing.T) {
	group, path := test.BPFGroup(t)
	program := acquireProgram(t, test.LoadBPF(t), "incoming")
	require.NoError(t, os.Remove(path))
	before := test.BPFDescriptors(t)
	require.NotEmpty(t, before, "the acquired program and its collection own BPF descriptors")

	link, err := program.AttachCgroup(group, bpf.Ingress)
	require.ErrorIs(t, err, test.ErrNotExist)
	require.Nil(t, link)
	require.Equal(t, before, test.BPFDescriptors(t))

	replacement, _ := test.BPFGroup(t)
	link, err = program.AttachCgroup(replacement, bpf.Ingress)
	require.NoError(t, err, "failed attachment leaves the program open")
	test.Cleanup(t, link)
}

func TestLinkHasOneSuccessfulConcurrentClose(t *testing.T) {
	group, _ := test.BPFGroup(t)
	program := acquireProgram(t, test.LoadBPF(t), "incoming")
	link, err := program.AttachCgroup(group, bpf.Ingress)
	require.NoError(t, err)
	test.Cleanup(t, link)

	results := make(chan error, 2)
	for range cap(results) {
		go func() {
			results <- link.Close()
		}()
	}
	require.ElementsMatch(t, []error{nil, os.ErrClosed}, []error{test.Receive(t, results), test.Receive(t, results)})
}

func acquireProgram(t *testing.T, collection *bpf.Collection, name string) *bpf.Program {
	t.Helper()
	program, err := collection.Program(name)
	require.NoError(t, err)
	test.Cleanup(t, program)
	return program
}

func packetCount(t *testing.T, counters *bpf.Map, key uint32) uint64 {
	t.Helper()
	values, err := counters.LookupPerCPU(word(key))
	require.NoError(t, err)

	var total uint64
	for _, value := range values {
		total += binary.NativeEndian.Uint64(value)
	}
	return total
}
