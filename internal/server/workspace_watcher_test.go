package server

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"developer-mount/internal/protocol"
)

func TestWorkspaceWatcherDetectsExternalChangesAndInvalidatesCaches(t *testing.T) {
	root := t.TempDir()
	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	journal := newJournalBroker(backend, time.Now, 64)
	watchID, startSeq, err := journal.Subscribe(backend.RootNodeID(), true)
	if err != nil {
		t.Fatal(err)
	}
	watcher := newWorkspaceWatcher(backend, journal, time.Hour, 100)
	if err := watcher.Initialize(); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(root, "external.txt")
	if err := os.WriteFile(path, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := watcher.ScanOnce(); err != nil {
		t.Fatal(err)
	}
	createEvents := pollWatcherEvents(t, journal, watchID, startSeq)
	if len(createEvents) != 1 || createEvents[0].EventType != protocol.EventCreate || createEvents[0].Path != "external.txt" || createEvents[0].NodeID == 0 {
		t.Fatalf("create events = %+v", createEvents)
	}
	lastSeq := createEvents[len(createEvents)-1].EventSeq

	entry, err := backend.Lookup(backend.RootNodeID(), "external.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backend.GetAttr(entry.NodeID); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("updated-size"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := watcher.ScanOnce(); err != nil {
		t.Fatal(err)
	}
	modifyEvents := pollWatcherEvents(t, journal, watchID, lastSeq)
	if len(modifyEvents) != 1 || modifyEvents[0].EventType != protocol.EventContentChanged {
		t.Fatalf("modify events = %+v", modifyEvents)
	}
	lastSeq = modifyEvents[len(modifyEvents)-1].EventSeq
	updated, err := backend.GetAttr(entry.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Size != int64(len("updated-size")) {
		t.Fatalf("updated size = %d", updated.Size)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := watcher.ScanOnce(); err != nil {
		t.Fatal(err)
	}
	deleteEvents := pollWatcherEvents(t, journal, watchID, lastSeq)
	if len(deleteEvents) != 1 || deleteEvents[0].EventType != protocol.EventDelete || deleteEvents[0].NodeID != entry.NodeID {
		t.Fatalf("delete events = %+v", deleteEvents)
	}
	if _, err := backend.GetAttr(entry.NodeID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("GetAttr(deleted) error = %v", err)
	}
}

func TestWorkspaceWatcherSkipsIgnoredDirectoriesAndBoundsScans(t *testing.T) {
	root := t.TempDir()
	ignored := filepath.Join(root, "node_modules")
	if err := os.Mkdir(ignored, 0o755); err != nil {
		t.Fatal(err)
	}
	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	journal := newJournalBroker(backend, time.Now, 64)
	watchID, startSeq, err := journal.Subscribe(backend.RootNodeID(), true)
	if err != nil {
		t.Fatal(err)
	}
	watcher := newWorkspaceWatcher(backend, journal, time.Hour, 100)
	if err := watcher.Initialize(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ignored, "package.js"), []byte("ignored"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := watcher.ScanOnce(); err != nil {
		t.Fatal(err)
	}
	if events := pollWatcherEvents(t, journal, watchID, startSeq); len(events) != 0 {
		t.Fatalf("ignored directory events = %+v", events)
	}

	limited := newWorkspaceWatcher(backend, journal, time.Hour, 1)
	if err := os.WriteFile(filepath.Join(root, "one.txt"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "two.txt"), []byte("2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := limited.Initialize(); !errors.Is(err, errWorkspaceScanLimit) {
		t.Fatalf("Initialize() error = %v, want scan limit", err)
	}
	if status := limited.Status(); status.LastError == "" {
		t.Fatalf("watcher status = %+v, want last error", status)
	}
}

func TestWorkspaceWatcherInternalDirectoryRenameRefreshesSubtree(t *testing.T) {
	root := t.TempDir()
	oldDir := filepath.Join(root, "old")
	if err := os.MkdirAll(filepath.Join(oldDir, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldDir, "nested", "file.txt"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	journal := newJournalBroker(backend, time.Now, 64)
	watchID, startSeq, err := journal.Subscribe(backend.RootNodeID(), true)
	if err != nil {
		t.Fatal(err)
	}
	watcher := newWorkspaceWatcher(backend, journal, time.Hour, 100)
	if err := watcher.Initialize(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(oldDir, filepath.Join(root, "new")); err != nil {
		t.Fatal(err)
	}
	watcher.MarkInternal(protocol.WatchEvent{EventType: protocol.EventRenameFrom, Path: "old"})
	watcher.MarkInternal(protocol.WatchEvent{EventType: protocol.EventRenameTo, Path: "new", OldPath: "old"})
	if err := watcher.ScanOnce(); err != nil {
		t.Fatal(err)
	}
	if events := pollWatcherEvents(t, journal, watchID, startSeq); len(events) != 0 {
		t.Fatalf("internal directory rename produced duplicate external events: %+v", events)
	}
}

func TestScanOnceKeepsLiveFileMissedByWalk(t *testing.T) {
	root := t.TempDir()
	payload := []byte("kept-live")
	if err := os.WriteFile(filepath.Join(root, "live.txt"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := backend.Lookup(backend.RootNodeID(), "live.txt")
	if err != nil {
		t.Fatal(err)
	}
	journal := newJournalBroker(backend, time.Now, 64)
	watchID, startSeq, err := journal.Subscribe(backend.RootNodeID(), true)
	if err != nil {
		t.Fatal(err)
	}
	watcher := newWorkspaceWatcher(backend, journal, time.Hour, 100)
	if err := watcher.Initialize(); err != nil {
		t.Fatal(err)
	}
	watcher.scanFn = func() (map[string]workspaceEntrySignature, error) {
		return map[string]workspaceEntrySignature{}, nil
	}
	if err := watcher.ScanOnce(); err != nil {
		t.Fatal(err)
	}
	if events := pollWatcherEvents(t, journal, watchID, startSeq); len(events) != 0 {
		t.Fatalf("missed walk emitted events = %+v", events)
	}
	handleID, _, err := backend.OpenFile(entry.NodeID, false, false)
	if err != nil {
		t.Fatalf("OpenFile(live) error = %v", err)
	}
	data, _, err := backend.ReadFile(handleID, 0, 64)
	if err != nil {
		t.Fatalf("ReadFile(live) error = %v", err)
	}
	if string(data) != string(payload) {
		t.Fatalf("live bytes = %q, want %q", data, payload)
	}
	_ = backend.CloseHandle(handleID)
}

func pollWatcherEvents(t *testing.T, journal *journalBroker, watchID, afterSeq uint64) []protocol.WatchEvent {
	t.Helper()
	resp, err := journal.Poll(watchID, afterSeq, 32)
	if err != nil {
		t.Fatal(err)
	}
	return resp.Events
}
