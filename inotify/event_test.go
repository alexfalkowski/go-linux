//go:build linux

package inotify_test

import (
	"bytes"
	"math"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/inotify"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/stretchr/testify/require"
)

func TestParsingPreservesWatchIDsCookiesNamesAndUnknownBits(t *testing.T) {
	expected := []inotify.Event{
		{Watch: 123, Mask: inotify.MovedFrom, Cookie: 0x12345678, Name: "old"},
		{Watch: math.MaxInt32, Mask: inotify.MovedTo | inotify.IsDir | 0x80000, Cookie: 0x12345678, Name: "new-\xff"},
		{Watch: -1, Mask: inotify.QueueOverflow},
		{Watch: 123, Mask: inotify.Ignored},
	}
	batch := make([]byte, 0, len(expected)*32)
	for _, event := range expected {
		batch = append(batch, test.InotifyRecord(event)...)
	}

	actual, err := inotify.ParseEvents(batch)
	require.NoError(t, err)

	clear(batch)
	require.Equal(t, expected, actual, "decoded names must survive buffer reuse")
}

func TestParsingEmptyBatchesReturnsNoEvents(t *testing.T) {
	for _, input := range [][]byte{nil, {}} {
		events, err := inotify.ParseEvents(input)
		require.NoError(t, err)
		require.Nil(t, events)
	}
}

func TestParsingRejectsMalformedBatchesWithoutReturningAPartialPrefix(t *testing.T) {
	valid := test.InotifyRecord(inotify.Event{Watch: 1, Mask: inotify.Create, Name: "child"})

	for _, scenario := range test.MalformedInotifyRecords(valid) {
		t.Run(scenario.Name, func(t *testing.T) {
			events, err := inotify.ParseEvents(scenario.Record)
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Nil(t, events)

			batch := append(bytes.Clone(valid), scenario.Record...)
			events, err = inotify.ParseEvents(batch)
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Nil(t, events, "a malformed suffix must not look like a complete batch")
		})
	}
}
