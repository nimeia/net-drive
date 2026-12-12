package server

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"developer-mount/internal/protocol"
)

func TestLargeWorkspaceServesAndReconcilesAfterLimit(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"one", "two"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0644); err != nil {
			t.Fatal(err)
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	s := New(ln.Addr().String())
	s.AuthToken = "test-workspace-watch-credential-2026"
	s.RootPath = root
	s.WatchMaxEntries = 1
	s.WatchInterval = time.Hour
	done := make(chan error, 1)
	go func() { done <- s.Serve(ln) }()
	defer func() {
		_ = s.Close()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	}()
	until := time.Now().Add(3 * time.Second)
	for !s.running.Load() {
		select {
		case err := <-done:
			done <- err
			t.Fatalf("serve: %v", err)
		default:
		}
		if time.Now().After(until) {
			t.Fatal("workspace not available")
		}
		time.Sleep(time.Millisecond)
	}
	if h, _ := s.SnapshotHealth(); h.Status != "degraded" {
		t.Fatalf("initial health %+v", h)
	}
	if _, err := s.Backend.Lookup(1, "one"); err != nil {
		t.Fatalf("lookup while degraded: %v", err)
	}
	id, seq, err := s.Journal.Subscribe(1, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "two")); err != nil {
		t.Fatal(err)
	}
	if err := s.workspaceWatcher.ScanOnce(); err != nil {
		t.Fatal(err)
	}
	if h, _ := s.SnapshotHealth(); !h.OK {
		t.Fatalf("health after recovery %+v", h)
	}
	poll, err := s.Journal.Poll(id, seq, 10)
	if err != nil || !poll.NeedsResync || poll.LatestSeq <= seq {
		t.Fatalf("gap %+v error %v", poll, err)
	}
	s.Journal.Append(protocol.WatchEvent{Path: "one", EventType: protocol.EventContentChanged})
	again, err := s.Journal.Poll(id, seq, 10)
	if err != nil || !again.NeedsResync {
		t.Fatalf("gap not preserved after append: %+v %v", again, err)
	}
	after, err := s.Journal.Poll(id, poll.LatestSeq, 10)
	if err != nil || len(after.Events) != 1 || after.NeedsResync {
		t.Fatalf("after resync: %+v %v", after, err)
	}
}

func TestChangedPathsIgnoreInternalAndCoalesce(t *testing.T) {
	root := t.TempDir()
	b, err := newMetadataBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	j := newJournalBroker(b, time.Now, 128)
	w := newWorkspaceWatcher(b, j, 10*time.Millisecond, 64)
	if err := w.Initialize(); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "node_modules"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"internal.txt", "external.txt", "node_modules/skip.txt"} {
		if err := os.WriteFile(filepath.Join(root, path), []byte("initial"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	w.MarkInternal(protocol.WatchEvent{Path: "internal.txt", EventType: protocol.EventCreate})
	events := make(chan []string, 2)
	events <- []string{"external.txt", "external.txt", "internal.txt", "node_modules/skip.txt"}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { w.runWithEvents(stop, events); close(done) }()
	defer func() { close(stop); <-done }()
	for until := time.Now().Add(2 * time.Second); j.latestSeq() == 0 && time.Now().Before(until); {
		time.Sleep(time.Millisecond)
	}
	if status := w.Status(); status.ChangesFound != 1 || status.Entries != 2 {
		t.Fatalf("incremental: %+v", status)
	}
	if err := os.Remove(filepath.Join(root, "external.txt")); err != nil {
		t.Fatal(err)
	}
	events <- nil // overflow forces a full walk
	for until := time.Now().Add(2 * time.Second); j.latestSeq() < 2 && time.Now().Before(until); {
		time.Sleep(time.Millisecond)
	}
	if status := w.Status(); status.ChangesFound != 2 || status.Entries != 1 {
		t.Fatalf("overflow: %+v", status)
	}
}

func TestResyncReplaysChangesDuringDirectoryWalk(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"src", "node_modules"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, dir, "file"), []byte("payload"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	b, err := newMetadataBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	j := newJournalBroker(b, time.Now, 64)
	id, _, err := j.Subscribe(1, true)
	if err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	reads := j.mu.Snapshot().Read.Acquires
	type result struct {
		snap protocol.ResyncResp
		err  error
	}
	snapshots := make(chan result, 1)
	go func() { snap, err := j.Resync(id); snapshots <- result{snap, err} }()
	// The subscription and start sequence are read before the walk blocks on b.mu.
	until := time.Now().Add(2 * time.Second)
	for j.mu.Snapshot().Read.Acquires < reads+2 {
		if time.Now().After(until) {
			b.mu.Unlock()
			t.Fatal("resync did not capture replay boundary")
		}
		time.Sleep(time.Millisecond)
	}
	appended := make(chan struct{})
	go func() {
		j.Append(protocol.WatchEvent{Path: "src/file", EventType: protocol.EventContentChanged})
		close(appended)
	}()
	select {
	case <-appended:
		b.mu.Unlock()
	case <-time.After(time.Second):
		b.mu.Unlock()
		t.Fatal("resync held journal lock across walk")
	}
	r := <-snapshots
	if r.err != nil || len(r.snap.Entries) != 3 || r.snap.Entries[2].RelativePath != "src/file" || r.snap.Entries[2].Entry.Size != 7 {
		t.Fatalf("resync entries %+v error %v", r.snap.Entries, r.err)
	}
	poll, err := j.Poll(id, r.snap.SnapshotSeq, 10)
	if err != nil || len(poll.Events) != 1 || poll.Events[0].Path != "src/file" {
		t.Fatalf("lost event: %+v error %v", poll, err)
	}
}
