package main

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"developer-mount/internal/server"
)

func startSoakServer(t *testing.T, root string, retention int) (*server.Server, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	srv := server.New(ln.Addr().String())
	srv.RootPath = root
	srv.AuthToken = "devmount-dev-token"
	srv.JournalRetention = retention
	srv.DisableWatch = true
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = ln.Close() })
	return srv, ln.Addr().String()
}

func TestSoakWatchLoopCatchesUpAfterOverflow(t *testing.T) {
	const retention = 3
	root := t.TempDir()
	srv, addr := startSoakServer(t, root, retention)
	cli, err := connectClient(addr, "soak-watch-catchup", newMetricStore())
	if err != nil {
		t.Fatalf("connectClient() error = %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })

	sub, err := cli.Subscribe(cli.RootNodeID, true)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	for i := 0; i < retention+1; i++ {
		created, err := cli.Create(cli.RootNodeID, "overflow-"+string(rune('a'+i))+".txt", false)
		if err != nil {
			t.Fatalf("Create() error = %v", err)
		}
		if _, err := cli.CloseHandle(created.HandleID); err != nil {
			t.Fatalf("CloseHandle() error = %v", err)
		}
	}
	probe, err := cli.PollEvents(sub.WatchID, sub.StartSeq, 16)
	if err != nil {
		t.Fatalf("PollEvents(probe) error = %v", err)
	}
	if !probe.Overflow || !probe.NeedsResync {
		t.Fatalf("probe = %+v, want overflow and needs_resync", probe)
	}
	t.Logf("probe overflow=%v needs_resync=%v latest=%d", probe.Overflow, probe.NeedsResync, probe.LatestSeq)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var received atomic.Int64
	errCh := make(chan error, 1)
	go func() {
		errCh <- watchWorker(ctx, cli, sub.WatchID, sub.StartSeq, newMetricStore(), &received)
	}()

	deadline := time.Now().Add(3 * time.Second)
	for {
		state, err := srv.Journal.PollForSession(cli.SessionID, sub.WatchID, sub.StartSeq, 1)
		if err != nil {
			t.Fatalf("PollForSession() error = %v", err)
		}
		if state.AckedSeq >= probe.LatestSeq {
			t.Logf("acked seq %d >= snapshot %d", state.AckedSeq, probe.LatestSeq)
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("acked seq = %d, want >= snapshot %d", state.AckedSeq, probe.LatestSeq)
		}
		time.Sleep(20 * time.Millisecond)
	}
	caughtUp := srv.SnapshotRuntime(time.Now())
	if caughtUp.Journal.MaxWatchBacklog >= retention {
		t.Fatalf("max watch backlog = %d, want < retention %d", caughtUp.Journal.MaxWatchBacklog, retention)
	}
	t.Logf("max watch backlog %d < retention %d", caughtUp.Journal.MaxWatchBacklog, retention)

	created, err := cli.Create(cli.RootNodeID, "after-catchup.txt", false)
	if err != nil {
		cancel()
		t.Fatalf("Create(after-catchup) error = %v", err)
	}
	if _, err := cli.CloseHandle(created.HandleID); err != nil {
		cancel()
		t.Fatalf("CloseHandle(after-catchup) error = %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for received.Load() < 1 {
		if time.Now().After(deadline) {
			t.Fatalf("events received after catch-up = %d, want >= 1", received.Load())
		}
		select {
		case err := <-errCh:
			t.Fatalf("watchWorker() error = %v", err)
		default:
		}
		time.Sleep(20 * time.Millisecond)
	}

	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("watchWorker() error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watchWorker did not return after cancel")
	}
}

func TestInWindowUnackedEventStaysReadable(t *testing.T) {
	root := t.TempDir()
	_, addr := startSoakServer(t, root, 8)
	cli, err := connectClient(addr, "soak-watch-inwindow", newMetricStore())
	if err != nil {
		t.Fatalf("connectClient() error = %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })

	sub, err := cli.Subscribe(cli.RootNodeID, true)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	created, err := cli.Create(cli.RootNodeID, "kept.txt", false)
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if _, err := cli.CloseHandle(created.HandleID); err != nil {
		t.Fatalf("CloseHandle() error = %v", err)
	}

	first, err := cli.PollEvents(sub.WatchID, sub.StartSeq, 16)
	if err != nil {
		t.Fatalf("PollEvents(first) error = %v", err)
	}
	if first.Overflow || first.NeedsResync || len(first.Events) == 0 {
		t.Fatalf("first poll = %+v, want an in-window event", first)
	}
	again, err := cli.PollEvents(sub.WatchID, sub.StartSeq, 16)
	if err != nil {
		t.Fatalf("PollEvents(again) error = %v", err)
	}
	if len(again.Events) == 0 || again.Events[0].EventSeq != first.Events[0].EventSeq {
		t.Fatalf("unacked poll = %+v, want event seq %d", again.Events, first.Events[0].EventSeq)
	}
	t.Logf("unacked event seq %d still returned", again.Events[0].EventSeq)
}
