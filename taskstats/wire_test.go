//go:build linux

package taskstats //nolint:testpackage // Wire fixtures exercise private taskstats decoders.

import (
	"math"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/netlink"
	"github.com/alexfalkowski/go-linux/v7/sched"
	"github.com/stretchr/testify/require"
)

const exampleFamily = 42

func TestDecodeExitBatch(t *testing.T) {
	task := test.TaskstatsTask(t, 317, 1200, 15)
	group := test.TaskstatsThreadGroup(t, 310, 2400, 60)
	extra := netlink.Attribute{Type: 255, Data: []byte{1}}
	exit := test.TaskstatsMessage(t, exampleFamily, 4, task, extra, group)

	records, err := decodeRecords([]netlink.Message{exit}, exampleFamily)
	require.NoError(t, err)
	require.Equal(t, []Record{
		{Kind: Task, ID: 317, UserCPU: 1200, SystemCPU: 15},
		{Kind: ThreadGroup, ID: 310, UserCPU: 2400, SystemCPU: 60},
	}, records)
}

func TestDecodePreservesFullWidthCPUTime(t *testing.T) {
	task := test.TaskstatsTask(t, 317, 1200, 15)
	group := test.TaskstatsThreadGroup(t, 310, math.MaxUint64, math.MaxUint64)
	exit := test.TaskstatsMessage(t, exampleFamily, 4, task, group)

	records, err := decodeRecords([]netlink.Message{exit}, exampleFamily)
	require.NoError(t, err)
	require.Equal(t, []Record{
		{Kind: Task, ID: 317, UserCPU: 1200, SystemCPU: 15},
		{Kind: ThreadGroup, ID: 310, UserCPU: math.MaxUint64, SystemCPU: math.MaxUint64},
	}, records)
	duration, ok := records[0].UserCPU.Duration()
	require.True(t, ok)
	require.Equal(t, 1200*time.Microsecond, duration)
	maximum := CPUTime(math.MaxInt64 / time.Microsecond)
	duration, ok = maximum.Duration()
	require.True(t, ok)
	require.Equal(t, time.Duration(maximum)*time.Microsecond, duration)
	duration, ok = (maximum + 1).Duration()
	require.False(t, ok)
	require.Zero(t, duration)
}

func TestDecodeRejectsInvalidRecordWithoutPartialBatch(t *testing.T) {
	task := test.TaskstatsTask(t, 317, 1200, 15)
	malformed := test.TaskstatsTask(t, 317, 0, 0)
	malformed.Data = malformed.Data[:22]
	exit := test.TaskstatsMessage(t, exampleFamily, 4, task, malformed)
	records, err := decodeRecords([]netlink.Message{exit}, exampleFamily)
	require.ErrorIs(t, err, netlink.ErrMalformed)
	require.Empty(t, records)
}

func TestDecodeReportsKernelLossWithoutPartialBatch(t *testing.T) {
	task := test.TaskstatsTask(t, 317, 1200, 15)
	exit := test.TaskstatsMessage(t, exampleFamily, 4, task)
	overrun := netlink.Message{Header: netlink.Header{Type: netlink.Overrun}}

	records, err := decodeRecords([]netlink.Message{exit, overrun}, exampleFamily)
	require.ErrorIs(t, err, test.ErrNoBufferSpace)
	require.Empty(t, records)
}

func TestRegistrationKeepsExitWithMatchingSequence(t *testing.T) {
	const portID = 269
	request := netlink.Header{Type: exampleFamily, Flags: netlink.Request | netlink.Acknowledge, Sequence: 1}
	task := test.TaskstatsTask(t, 317, 1200, 15)
	exit := test.TaskstatsMessage(t, exampleFamily, request.Sequence, task)
	ack := test.TaskstatsAck(t, request, portID)

	records, acknowledged, err := registrationDatagram([]netlink.Message{exit, ack}, request, portID)
	require.NoError(t, err)
	require.True(t, acknowledged)
	require.Len(t, records, 1)
	require.Equal(t, uint32(317), records[0].ID)

	records, acknowledged, err = registrationDatagram([]netlink.Message{exit}, request, portID)
	require.NoError(t, err)
	require.False(t, acknowledged)
	require.Len(t, records, 1)
}

func TestRegistrationRejectsNonmatchingAcknowledgement(t *testing.T) {
	const portID = 269
	request := netlink.Header{Type: exampleFamily, Flags: netlink.Request | netlink.Acknowledge, Sequence: 1}
	ack := test.TaskstatsAck(t, request, portID)
	ack.Header.Sequence++

	records, acknowledged, err := registrationDatagram([]netlink.Message{ack}, request, portID)
	require.ErrorIs(t, err, netlink.ErrUnexpectedReply)
	require.False(t, acknowledged)
	require.Empty(t, records)
}

func TestCPUListUsesRangesAndSparseIDs(t *testing.T) {
	cpus, err := sched.NewCPUSet(9, 2, 0, 7, 1, 6, 9, 8)
	require.NoError(t, err)
	require.Equal(t, "0-2,6-9", cpuList(cpus.CPUs()))
}
