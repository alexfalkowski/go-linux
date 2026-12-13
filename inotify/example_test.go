//go:build linux

package inotify_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/alexfalkowski/go-linux/v7/inotify"
)

func ExampleWatcher() {
	directory, err := os.MkdirTemp("", "inotify-example-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(directory)

	watcher, err := inotify.New()
	if err != nil {
		panic(err)
	}
	defer watcher.Close()

	if err := watcher.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		panic(err)
	}

	id, err := watcher.AddWatch(directory, inotify.Create|inotify.OnlyDir)
	if err != nil {
		panic(err)
	}

	if err := os.WriteFile(filepath.Join(directory, "message"), []byte("hello"), 0o600); err != nil {
		panic(err)
	}

	for event, err := range watcher.Events() {
		if err != nil {
			panic(err)
		}

		fmt.Println(event.Watch == id, event.Mask == inotify.Create, event.Name)
		break
	}

	// Output: true true message
}

func ExampleWatcher_Events() {
	directory, err := os.MkdirTemp("", "inotify-events-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(directory)

	watcher, err := inotify.New()
	if err != nil {
		panic(err)
	}
	defer watcher.Close()

	if err := watcher.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		panic(err)
	}

	if _, err := watcher.AddWatch(directory, inotify.Create|inotify.OnlyDir); err != nil {
		panic(err)
	}

	for _, name := range []string{"first", "second"} {
		if err := os.WriteFile(filepath.Join(directory, name), nil, 0o600); err != nil {
			panic(err)
		}
	}

	// Reuse this sequence to retain the unread portion of a batch after break.
	events := watcher.Events()
	for range 2 {
		for event, err := range events {
			if err != nil {
				panic(err)
			}

			fmt.Println(event.Name)
			break
		}
	}

	// Output:
	// first
	// second
}

func ExampleWatcher_Events_channel() {
	directory, err := os.MkdirTemp("", "inotify-channel-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(directory)

	watcher, err := inotify.New()
	if err != nil {
		panic(err)
	}
	defer watcher.Close()

	if _, err := watcher.AddWatch(directory, inotify.Create); err != nil {
		panic(err)
	}

	if err := os.WriteFile(filepath.Join(directory, "message"), nil, 0o600); err != nil {
		panic(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// This application owns the whole watch session: cancellation closes it.
	closed := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		watcher.Close()
		close(closed)
	})
	defer func() {
		if !stop() {
			<-closed
		}
	}()

	events := make(chan inotify.Event)
	done := make(chan error, 1)
	go func() {
		defer close(events)

		done <- forwardEvents(ctx, watcher, events)
	}()

	select {
	case event := <-events:
		fmt.Println(event.Name)
	case <-ctx.Done():
		panic(ctx.Err())
	}

	cancel()
	if err := <-done; !errors.Is(err, os.ErrClosed) && !errors.Is(err, context.Canceled) {
		panic(err)
	}

	// Output: message
}

func ExampleWatcher_RemoveWatch() {
	directory, err := os.MkdirTemp("", "inotify-removal-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(directory)

	watcher, err := inotify.New()
	if err != nil {
		panic(err)
	}
	defer watcher.Close()

	if err := watcher.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		panic(err)
	}

	id, err := watcher.AddWatch(directory, inotify.AllEvents)
	if err != nil {
		panic(err)
	}

	if err := watcher.RemoveWatch(id); err != nil {
		panic(err)
	}

	events, err := watcher.ReadEvents(make([]byte, 4096))
	if err != nil {
		panic(err)
	}

	for _, event := range events {
		fmt.Println(event.Watch == id, event.Mask == inotify.Ignored)
	}

	// Output: true true
}

func ExampleWatcher_directoryIndex() {
	directory, err := os.MkdirTemp("", "inotify-index-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(directory)

	oldPath := filepath.Join(directory, "old")
	if err := os.WriteFile(oldPath, nil, 0o600); err != nil {
		panic(err)
	}

	watcher, err := inotify.New()
	if err != nil {
		panic(err)
	}
	defer watcher.Close()

	index, err := newDirectoryIndex(watcher, directory)
	if err != nil {
		panic(err)
	}
	fmt.Println(slices.Sorted(maps.Keys(index.names)))

	if err := os.Rename(oldPath, filepath.Join(directory, "new")); err != nil {
		panic(err)
	}
	if err := watcher.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		panic(err)
	}

	events, err := watcher.ReadEvents(make([]byte, 4096))
	if err != nil {
		panic(err)
	}
	for _, event := range events {
		from, err := index.apply(event)
		if err != nil {
			panic(err)
		}
		fmt.Printf("name %q, rename source %q, index %v\n", event.Name, from, slices.Sorted(maps.Keys(index.names)))
	}

	// Output:
	// [old]
	// name "old", rename source "", index []
	// name "new", rename source "old", index [new]
}

func newDirectoryIndex(watcher *inotify.Watcher, directory string) (*directoryIndex, error) {
	// Subscribe first so changes during the initial scan can be reconciled.
	id, err := watcher.AddWatch(directory, inotify.Create|inotify.Delete|inotify.MoveEvents|inotify.OnlyDir)
	if err != nil {
		return nil, err
	}

	index := &directoryIndex{directory: directory, watch: id, moves: make(map[uint32]string)}
	if err := index.rescan(); err != nil {
		return nil, err
	}
	return index, nil
}

// directoryIndex indexes the immediate children of one stable directory path.
type directoryIndex struct {
	names     map[string]struct{}
	moves     map[uint32]string
	directory string
	watch     inotify.WatchID
}

// apply reconciles a name and returns the source name of a paired rename.
func (index *directoryIndex) apply(event inotify.Event) (string, error) {
	// Queue loss belongs to the watcher and has no directory watch ID.
	if event.Mask&inotify.QueueOverflow != 0 {
		clear(index.moves)
		return "", index.rescan()
	}
	if event.Watch != index.watch || event.Name == "" {
		return "", nil
	}

	// A delayed notification may refer to a name that was removed or recreated.
	// Lstat also counts symlinks whose targets are absent.
	_, err := os.Lstat(filepath.Join(index.directory, event.Name))
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		delete(index.names, event.Name)
	} else {
		index.names[event.Name] = struct{}{}
	}

	if event.Cookie == 0 {
		return "", nil
	}
	switch {
	case event.Mask&inotify.MovedFrom != 0:
		// A move out may never have a partner. Bound the pending history;
		// name membership has already been updated independently.
		const maxPendingMoves = 256
		if len(index.moves) == maxPendingMoves {
			clear(index.moves)
		}
		index.moves[event.Cookie] = event.Name
	case event.Mask&inotify.MovedTo != 0:
		from := index.moves[event.Cookie]
		delete(index.moves, event.Cookie)
		return from, nil
	}
	return "", nil
}

func (index *directoryIndex) rescan() error {
	entries, err := os.ReadDir(index.directory)
	if err != nil {
		return err
	}

	names := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		names[entry.Name()] = struct{}{}
	}
	index.names = names
	return nil
}

// forwardEvents is an application-owned channel adapter. Cancelable sends keep
// a stopped consumer from stranding its producer; session cancellation must also
// close the watcher to interrupt a read, as the example arranges above.
func forwardEvents(ctx context.Context, watcher *inotify.Watcher, events chan<- inotify.Event) error {
	for event, err := range watcher.Events() {
		if err != nil {
			return err
		}

		select {
		case events <- event:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}
