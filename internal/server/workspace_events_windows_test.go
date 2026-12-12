//go:build windows

package server

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestWorkspaceNotificationsOnWindows(t *testing.T) {
	root := t.TempDir()
	stop := make(chan struct{})
	batches := workspaceEvents(root, stop)
	if batches == nil {
		t.Fatal("native directory notifications unavailable")
	}
	defer func() {
		close(stop)
		timer := time.After(2 * time.Second)
		for {
			select {
			case _, ok := <-batches:
				if !ok {
					return
				}
			case <-timer:
				t.Fatal("pending notification did not cancel")
			}
		}
	}()
	select {
	case _, ok := <-batches:
		if !ok {
			t.Fatal("watcher stopped before first notification")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watcher did not arm")
	}
	const name = "文档📁.txt"
	if err := os.WriteFile(filepath.Join(root, name), []byte("change"), 0644); err != nil {
		t.Fatal(err)
	}
	timer := time.After(3 * time.Second)
	for {
		select {
		case paths, ok := <-batches:
			if !ok {
				t.Fatal("native watcher exited")
			}
			if slices.Contains(paths, name) {
				return
			}
		case <-timer:
			t.Fatal("changed path was not reported")
		}
	}
}

func TestNotificationBufferOverflowAndTruncation(t *testing.T) {
	for _, b := range [][]byte{nil, make([]byte, 11), make([]byte, 12), {16, 0, 0, 0, 1, 0, 0, 0, 2, 0, 0, 0, 65, 0, 0, 0}, {0, 0, 0, 0, 1, 0, 0, 0, 4, 0, 0, 0, 65, 0}} {
		if got := changedPaths(b); got != nil {
			t.Fatalf("partial notification: %v", got)
		}
	}
}
