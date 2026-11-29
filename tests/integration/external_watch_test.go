package integration

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"developer-mount/internal/clientcore"
	"developer-mount/internal/protocol"
)

func TestMaintainWatchReceivesExternalWorkspaceChanges(t *testing.T) {
	root := t.TempDir()
	cli := newConnectedClient(t, root, 64)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := make(chan protocol.WatchEvent, 4)
	done := make(chan error, 1)
	go func() {
		done <- cli.MaintainWatch(ctx, clientcore.WatchOptions{
			NodeID:    cli.RootNodeID,
			Recursive: true,
			PollEvery: 50 * time.Millisecond,
			OnEvents: func(batch []protocol.WatchEvent) error {
				for _, event := range batch {
					events <- event
				}
				return nil
			},
		})
	}()

	deadline := time.Now().Add(3 * time.Second)
	for len(cli.SnapshotState().TrackedWatches) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(cli.SnapshotState().TrackedWatches) == 0 {
		t.Fatal("watch subscription was not established")
	}

	if err := os.WriteFile(filepath.Join(root, "external-change.txt"), []byte("outside protocol"), 0o644); err != nil {
		t.Fatal(err)
	}

	select {
	case event := <-events:
		if event.EventType != protocol.EventCreate || event.Path != "external-change.txt" {
			t.Fatalf("external event = %+v", event)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for external workspace event")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("MaintainWatch() error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("MaintainWatch() did not stop")
	}
}
