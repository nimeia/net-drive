package server

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"developer-mount/internal/protocol"
)

func TestJournalPollMaxEventsAndAckMonotonic(t *testing.T) {
	root := t.TempDir()
	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatalf("newMetadataBackend() error = %v", err)
	}
	j := newJournalBroker(backend, func() time.Time { return time.Date(2026, 3, 16, 12, 0, 0, 0, time.UTC) }, 16)

	watchID, startSeq, err := j.Subscribe(backend.RootNodeID(), true)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	if startSeq != 0 {
		t.Fatalf("startSeq = %d, want 0", startSeq)
	}

	j.Append(protocol.WatchEvent{EventType: protocol.EventCreate, Path: "a.txt"})
	j.Append(protocol.WatchEvent{EventType: protocol.EventCreate, Path: "b.txt"})
	j.Append(protocol.WatchEvent{EventType: protocol.EventCreate, Path: "c.txt"})

	resp, err := j.Poll(watchID, 0, 2)
	if err != nil {
		t.Fatalf("Poll() error = %v", err)
	}
	if len(resp.Events) != 2 || resp.LatestSeq != 3 {
		t.Fatalf("poll len/latest = %d/%d, want 2/3", len(resp.Events), resp.LatestSeq)
	}

	acked, err := j.Ack(watchID, resp.Events[1].EventSeq)
	if err != nil {
		t.Fatalf("Ack(high) error = %v", err)
	}
	if acked != resp.Events[1].EventSeq {
		t.Fatalf("AckedSeq = %d, want %d", acked, resp.Events[1].EventSeq)
	}
	acked, err = j.Ack(watchID, 1)
	if err != nil {
		t.Fatalf("Ack(low) error = %v", err)
	}
	if acked != resp.Events[1].EventSeq {
		t.Fatalf("AckedSeq after lower ack = %d, want monotonic %d", acked, resp.Events[1].EventSeq)
	}
}

func TestJournalWrapMaintainsSequenceAndBacklog(t *testing.T) {
	backend, err := newMetadataBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	j := newJournalBroker(backend, time.Now, 3)
	id, _, err := j.Subscribe(backend.RootNodeID(), true)
	if err != nil {
		t.Fatal(err)
	}
	for range 8 {
		j.Append(protocol.WatchEvent{EventType: protocol.EventCreate, Path: "item"})
	}
	if page, err := j.Poll(id, 4, 3); err != nil || !page.NeedsResync {
		t.Fatalf("missing overflow: %+v, %v", page, err)
	}
	page, err := j.Poll(id, 5, 2)
	if err != nil || page.LatestSeq != 8 || len(page.Events) != 2 || page.Events[0].EventSeq != 6 || page.Events[1].EventSeq != 7 {
		t.Fatalf("wrapped page = %+v, %v", page, err)
	}
	if _, err := j.Ack(id, 7); err != nil {
		t.Fatal(err)
	}
	if snap := j.RuntimeSnapshot(); snap.OldestSeq != 6 || snap.LatestSeq != 8 || snap.TotalBacklog != 1 {
		t.Fatalf("bad snapshot: %+v", snap)
	}
}

func TestJournalWatchNotFoundErrors(t *testing.T) {
	root := t.TempDir()
	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatalf("newMetadataBackend() error = %v", err)
	}
	j := newJournalBroker(backend, time.Now, 8)

	if _, err := j.Poll(999999, 0, 16); err == nil || err.Error() != "watch not found" {
		t.Fatalf("Poll() error = %v, want watch not found", err)
	}
	if _, err := j.Ack(999999, 1); err == nil || err.Error() != "watch not found" {
		t.Fatalf("Ack() error = %v, want watch not found", err)
	}
	if _, err := j.Resync(999999); err == nil || err.Error() != "watch not found" {
		t.Fatalf("Resync() error = %v, want watch not found", err)
	}
}

func TestPathMatchesWatchVariants(t *testing.T) {
	tests := []struct {
		name      string
		root      string
		recursive bool
		path      string
		want      bool
	}{
		{name: "recursive-root-matches-nested", root: "", recursive: true, path: "a/b.txt", want: true},
		{name: "non-recursive-root-rejects-nested", root: "", recursive: false, path: "a/b.txt", want: false},
		{name: "non-recursive-root-allows-direct-child", root: "", recursive: false, path: "a.txt", want: true},
		{name: "recursive-subtree-matches-child", root: "src", recursive: true, path: "src/main.go", want: true},
		{name: "recursive-subtree-matches-grandchild", root: "src", recursive: true, path: "src/internal/x.go", want: true},
		{name: "non-recursive-subtree-rejects-grandchild", root: "src", recursive: false, path: "src/internal/x.go", want: false},
		{name: "old-path-cleaning", root: "./src/", recursive: true, path: "./src/main.go", want: true},
		{name: "different-subtree", root: "src", recursive: true, path: "docs/readme.md", want: false},
	}
	for _, tt := range tests {
		if got := pathMatchesWatch(tt.root, tt.recursive, tt.path); got != tt.want {
			t.Fatalf("%s: pathMatchesWatch(%q,%v,%q) = %v, want %v", tt.name, tt.root, tt.recursive, tt.path, got, tt.want)
		}
	}
}

func TestJournalResubscribeUnknownPreviousWatchUsesExplicitNode(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "nested"), 0o755); err != nil {
		t.Fatalf("Mkdir() error = %v", err)
	}
	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatalf("newMetadataBackend() error = %v", err)
	}
	j := newJournalBroker(backend, time.Now, 16)

	results, err := j.Resubscribe([]protocol.ResubscribeSpec{{
		PreviousWatchID: 7777,
		NodeID:          backend.RootNodeID(),
		Recursive:       false,
		AfterSeq:        5,
	}})
	if err != nil {
		t.Fatalf("Resubscribe() error = %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("len(results) = %d, want 1", len(results))
	}
	if results[0].Error != "" || results[0].WatchID == 0 {
		t.Fatalf("unexpected result = %+v", results[0])
	}
	if results[0].StartSeq != 5 || results[0].AckedSeq != 5 {
		t.Fatalf("start/acked = %d/%d, want 5/5", results[0].StartSeq, results[0].AckedSeq)
	}
}

func TestJournalConcurrentAppendAckStaysWithinLatest(t *testing.T) {
	root := t.TempDir()
	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatalf("newMetadataBackend() error = %v", err)
	}
	const (
		writers     = 32
		perWriter   = 200
		retention   = writers * perWriter
		totalEvents = writers * perWriter
	)
	j := newJournalBroker(backend, time.Now, retention)
	watchID, startSeq, err := j.Subscribe(backend.RootNodeID(), true)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}

	var appended atomic.Int64
	errCh := make(chan error, 1)
	var wg sync.WaitGroup
	wg.Add(writers + 1)
	go func() {
		defer wg.Done()
		after := startSeq
		for {
			resp, pollErr := j.Poll(watchID, after, 128)
			if pollErr != nil {
				select {
				case errCh <- pollErr:
				default:
				}
				return
			}
			var prev uint64
			for i, evt := range resp.Events {
				if evt.EventSeq > resp.LatestSeq {
					select {
					case errCh <- fmt.Errorf("event seq %d exceeds latest %d", evt.EventSeq, resp.LatestSeq):
					default:
					}
					return
				}
				if i > 0 && evt.EventSeq <= prev {
					select {
					case errCh <- fmt.Errorf("events out of order: %d then %d", prev, evt.EventSeq):
					default:
					}
					return
				}
				prev = evt.EventSeq
			}
			if len(resp.Events) > 0 {
				seq := resp.Events[len(resp.Events)-1].EventSeq
				if _, ackErr := j.Ack(watchID, seq); ackErr != nil {
					select {
					case errCh <- ackErr:
					default:
					}
					return
				}
				after = seq
			}
			if appended.Load() >= totalEvents && len(resp.Events) == 0 && after >= resp.LatestSeq {
				return
			}
			if len(resp.Events) == 0 {
				time.Sleep(time.Millisecond)
			}
		}
	}()
	for writer := 0; writer < writers; writer++ {
		go func(writer int) {
			defer wg.Done()
			for n := 0; n < perWriter; n++ {
				j.Append(protocol.WatchEvent{
					EventType: protocol.EventCreate,
					Path:      fmt.Sprintf("w%d-%d.txt", writer, n),
				})
				appended.Add(1)
			}
		}(writer)
	}
	wg.Wait()
	select {
	case err := <-errCh:
		t.Fatalf("concurrent append/ack: %v", err)
	default:
	}

	resp, err := j.Poll(watchID, 0, uint32(totalEvents))
	if err != nil {
		t.Fatalf("Poll(full) error = %v", err)
	}
	if len(resp.Events) != totalEvents {
		t.Fatalf("retained events = %d, want %d", len(resp.Events), totalEvents)
	}
	for i, evt := range resp.Events {
		want := uint64(i + 1)
		if evt.EventSeq != want {
			t.Fatalf("events[%d].EventSeq = %d, want %d", i, evt.EventSeq, want)
		}
	}
	if resp.LatestSeq != totalEvents {
		t.Fatalf("latest = %d, want %d", resp.LatestSeq, totalEvents)
	}
	t.Logf("concurrent appends=%d latest=%d ack accepted", totalEvents, resp.LatestSeq)
}

func TestJournalResubscribeIsIdempotentAndReplacesOldWatch(t *testing.T) {
	root := t.TempDir()
	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	j := newJournalBroker(backend, time.Now, 16)
	const sessionID = 42
	oldWatchID, startSeq, err := j.SubscribeForSession(sessionID, backend.RootNodeID(), true)
	if err != nil {
		t.Fatal(err)
	}
	spec := protocol.ResubscribeSpec{PreviousWatchID: oldWatchID, NodeID: backend.RootNodeID(), Recursive: true, AfterSeq: startSeq}
	first, err := j.ResubscribeForSession(sessionID, []protocol.ResubscribeSpec{spec})
	if err != nil {
		t.Fatal(err)
	}
	second, err := j.ResubscribeForSession(sessionID, []protocol.ResubscribeSpec{spec})
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 || len(second) != 1 || first[0].WatchID != second[0].WatchID {
		t.Fatalf("resubscribe results first=%+v second=%+v", first, second)
	}
	_, watchCount := j.Counts()
	if watchCount != 1 {
		t.Fatalf("watch count = %d, want 1", watchCount)
	}
	if _, err := j.PollForSession(sessionID, oldWatchID, 0, 1); err == nil {
		t.Fatal("old watch still exists after resubscribe")
	}
}

func TestJournalConcurrentResubscribe(t *testing.T) {
	backend, err := newMetadataBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const sessionID = 42
	j := newJournalBroker(backend, time.Now, 16)
	id, _, err := j.SubscribeForSession(sessionID, backend.RootNodeID(), true)
	if err != nil {
		t.Fatal(err)
	}
	for round := range 32 {
		spec := protocol.ResubscribeSpec{PreviousWatchID: id, NodeID: backend.RootNodeID(), Recursive: true}
		var wg sync.WaitGroup
		var ids [16]uint64
		start := make(chan struct{})
		for i := range ids {
			wg.Go(func() {
				<-start
				results, err := j.ResubscribeForSession(sessionID, []protocol.ResubscribeSpec{spec})
				if err != nil || len(results) != 1 || results[0].Error != "" {
					t.Errorf("resubscribe: results=%+v err=%v", results, err)
					return
				}
				ids[i] = results[0].WatchID
			})
		}
		close(start)
		wg.Wait()
		if _, watches := j.Counts(); watches != 1 || len(j.recoveredWatches) != 1 {
			t.Fatalf("round %d: %d watches, %d recovery records", round, watches, len(j.recoveredWatches))
		}
		id = ids[0]
		for _, got := range ids {
			if got == 0 || got != id {
				t.Fatalf("round %d: conflicting watch IDs %v", round, ids)
			}
		}
	}
	if err := j.UnsubscribeForSession(sessionID, id); err != nil {
		t.Fatal(err)
	}
	if _, watches := j.Counts(); watches != 0 || len(j.recoveredWatches) != 0 {
		t.Fatalf("unsubscribe left %d watches and %d recovery records", watches, len(j.recoveredWatches))
	}
}
