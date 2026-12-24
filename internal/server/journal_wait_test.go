package server

import (
	"testing"
	"time"

	"developer-mount/internal/protocol"
)

func TestJournalPollWaitDeliversCreate(t *testing.T) {
	root := t.TempDir()
	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatalf("newMetadataBackend() error = %v", err)
	}
	j := newJournalBroker(backend, time.Now, 16)
	watchID, startSeq, err := j.Subscribe(backend.RootNodeID(), true)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	go func() {
		time.Sleep(30 * time.Millisecond)
		j.Append(protocol.WatchEvent{EventType: protocol.EventCreate, Path: "pushed.txt"})
	}()
	started := time.Now()
	resp, err := j.PollWait(0, watchID, startSeq, 8, 500*time.Millisecond)
	if err != nil {
		t.Fatalf("PollWait() error = %v", err)
	}
	if len(resp.Events) != 1 || resp.Events[0].Path != "pushed.txt" {
		t.Fatalf("PollWait events = %+v", resp.Events)
	}
	if time.Since(started) > 400*time.Millisecond {
		t.Fatalf("PollWait took %s, want prompt push", time.Since(started))
	}
}
