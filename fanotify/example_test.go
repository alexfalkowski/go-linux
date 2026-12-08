//go:build linux

package fanotify_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/fanotify"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/stretchr/testify/require"
)

// Closing the sample file after writing produces an event with its size.
//
//	closed after writing: 5 bytes
func ExampleGroup() {
	group, err := fanotify.New(fanotify.Notification)
	if err != nil {
		panic(err)
	}
	defer group.Close()

	if err := group.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		panic(err)
	}

	directory, err := os.MkdirTemp("", "fanotify-example-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(directory)

	if err := group.AddMark(directory, fanotify.CloseWrite|fanotify.EventOnChild, fanotify.OnlyDir); err != nil {
		panic(err)
	}

	if err := os.WriteFile(filepath.Join(directory, "message"), []byte("hello"), 0o600); err != nil {
		panic(err)
	}

	for event, err := range group.Events() {
		if err != nil {
			panic(err)
		}

		info, err := event.Stat()
		if err != nil {
			panic(err)
		}
		fmt.Printf("closed after writing: %d bytes\n", info.Size())
		// The event's file closes here, even when the loop breaks.
		break
	}
}

// The waiting opener reports the result after the listener allows the request.
//
//	open allowed
func ExampleEvent_Respond() {
	group, err := fanotify.New(fanotify.Content)
	if err != nil {
		panic(err)
	}
	defer group.Close()

	if err := group.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		panic(err)
	}

	file, err := os.CreateTemp("", "fanotify-permission-")
	if err != nil {
		panic(err)
	}
	defer os.Remove(file.Name())
	defer file.Close()

	if err := group.AddMark(file.Name(), fanotify.OpenPermission, 0); err != nil {
		panic(err)
	}

	opened := make(chan error, 1)
	go func() {
		file, err := os.Open(file.Name())
		if err != nil {
			opened <- err
			return
		} else {
			opened <- file.Close()
		}
	}()

	for event, err := range group.Events() {
		if err != nil {
			panic(err)
		}

		// Inspect content with event.ReadAt if needed, then decide explicitly.
		if err := event.Respond(fanotify.Allow); err != nil {
			panic(err)
		}
		break
	}

	if err := <-opened; err != nil {
		panic(err)
	}
	fmt.Println("open allowed")
}

func TestExamples(t *testing.T) {
	if !test.FanotifyNamespace(t) {
		return
	}

	require.Equal(t, "closed after writing: 5 bytes\n", test.ExampleOutput(t, ExampleGroup))
	require.Equal(t, "open allowed\n", test.ExampleOutput(t, ExampleEvent_Respond))
}
