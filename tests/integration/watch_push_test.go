package integration

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"developer-mount/internal/clientcore"
	"developer-mount/internal/protocol"
)

func TestWatchPushWaitDeliversExternalCreate(t *testing.T) {
	root := t.TempDir()
	cli := newConnectedClient(t, root, 64)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := make(chan protocol.WatchEvent, 4)
	done := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		done <- cli.MaintainWatch(ctx, clientcore.WatchOptions{
			NodeID:    cli.RootNodeID,
			Recursive: true,
			PollEvery: 50 * time.Millisecond,
			PushWait:  400 * time.Millisecond,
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
	close(started)

	waited := time.Now()
	if err := os.WriteFile(filepath.Join(root, "pushed.txt"), []byte("from-disk"), 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-events:
		if event.EventType != protocol.EventCreate || event.Path != "pushed.txt" {
			t.Fatalf("push event = %+v", event)
		}
		if time.Since(waited) > time.Second {
			t.Fatalf("push wait took %s", time.Since(waited))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for push create")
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

func TestWatchOverflowReportsDegradedHealth(t *testing.T) {
	root := t.TempDir()
	cli := newConnectedClient(t, root, 8)

	sub, err := cli.Subscribe(cli.RootNodeID, true)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	for i := 0; i < 20; i++ {
		name := fmt.Sprintf("overflow-%02d.txt", i)
		created, err := cli.Create(cli.RootNodeID, name, false)
		if err != nil {
			t.Fatalf("Create(%s) error = %v", name, err)
		}
		if _, err := cli.CloseHandle(created.HandleID); err != nil {
			t.Fatalf("CloseHandle(%s) error = %v", name, err)
		}
	}

	healthCh := make(chan clientcore.WatchHealth, 4)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- cli.MaintainWatch(ctx, clientcore.WatchOptions{
			NodeID:               cli.RootNodeID,
			Recursive:            true,
			PollEvery:            20 * time.Millisecond,
			PushWait:             50 * time.Millisecond,
			InvalidateOnOverflow: true,
			OnHealth: func(health clientcore.WatchHealth) {
				select {
				case healthCh <- health:
				default:
				}
			},
			OnResync: func(protocol.ResyncResp) error { return nil },
		})
	}()

	select {
	case health := <-healthCh:
		if !health.Degraded || health.OverflowCount == 0 {
			t.Fatalf("overflow health = %+v", health)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for overflow health")
	}

	resp, err := cli.PollEvents(sub.WatchID, sub.StartSeq, 8)
	if err != nil {
		t.Fatalf("PollEvents() error = %v", err)
	}
	if !resp.Overflow && !resp.NeedsResync && len(resp.Events) == 0 {
		t.Fatalf("expected overflow or resync after retained journal wrapped: %+v", resp)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("MaintainWatch() did not stop")
	}
}
