package server

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"developer-mount/internal/protocol"
)

type watchSubscription struct {
	ID             uint64
	recoveredFrom  uint64
	OwnerSessionID uint64
	NodeID         uint64
	RelPath        string
	Recursive      bool
	AckedSeq       uint64
}

type recoveredWatchKey struct {
	sessionID       uint64
	previousWatchID uint64
}

type journalBroker struct {
	backend   *metadataBackend
	now       func() time.Time
	retention int

	nextSeq     atomic.Uint64
	nextWatchID atomic.Uint64

	mu               observedRWMutex
	events           []protocol.WatchEvent
	oldest           int // index of the oldest retained event
	watches          map[uint64]*watchSubscription
	recoveredWatches map[recoveredWatchKey]uint64
	waitMu           sync.Mutex
	waitCh           chan struct{}
}

func newJournalBroker(backend *metadataBackend, now func() time.Time, retention int) *journalBroker {
	if retention <= 0 {
		retention = 256
	}
	j := &journalBroker{
		backend:          backend,
		now:              now,
		retention:        retention,
		watches:          make(map[uint64]*watchSubscription),
		recoveredWatches: make(map[recoveredWatchKey]uint64),
		waitCh:           make(chan struct{}),
	}
	j.nextWatchID.Store(5000)
	return j
}

func (j *journalBroker) latestSeq() uint64 {
	j.mu.RLock()
	defer j.mu.RUnlock()
	return j.nextSeq.Load()
}

func (j *journalBroker) Counts() (events, watches int) {
	j.mu.RLock()
	defer j.mu.RUnlock()
	return len(j.events), len(j.watches)
}

func (j *journalBroker) Subscribe(nodeID uint64, recursive bool) (uint64, uint64, error) {
	return j.SubscribeForSession(0, nodeID, recursive)
}

func (j *journalBroker) SubscribeForSession(sessionID, nodeID uint64, recursive bool) (uint64, uint64, error) {
	relPath, err := j.backend.RelPathByNodeID(nodeID)
	if err != nil {
		return 0, 0, err
	}
	watchID := j.nextWatchID.Add(1)
	startSeq := j.latestSeq()
	j.mu.Lock()
	j.watches[watchID] = &watchSubscription{ID: watchID, OwnerSessionID: sessionID, NodeID: nodeID, RelPath: relPath, Recursive: recursive, AckedSeq: startSeq}
	j.mu.Unlock()
	return watchID, startSeq, nil
}

func (j *journalBroker) Poll(watchID, afterSeq uint64, maxEvents uint32) (protocol.PollEventsResp, error) {
	return j.PollForSession(0, watchID, afterSeq, maxEvents)
}

func (j *journalBroker) PollForSession(sessionID, watchID, afterSeq uint64, maxEvents uint32) (protocol.PollEventsResp, error) {
	watch, err := j.watchForSession(sessionID, watchID)
	if err != nil {
		return protocol.PollEventsResp{}, err
	}
	if maxEvents == 0 {
		maxEvents = 128
	}

	j.mu.RLock()
	defer j.mu.RUnlock()
	resp := protocol.PollEventsResp{LatestSeq: j.nextSeq.Load(), AckedSeq: watch.AckedSeq}
	if afterSeq >= resp.LatestSeq {
		return resp, nil
	}
	if len(j.events) == 0 {
		resp.Overflow, resp.NeedsResync = true, true
		return resp, nil
	}
	oldestSeq := j.events[j.oldest].EventSeq
	if afterSeq+1 < oldestSeq {
		resp.Overflow = true
		resp.NeedsResync = true
		return resp, nil
	}
	// Sequence numbers are contiguous. Skip acknowledged entries directly.
	for i := int(afterSeq + 1 - oldestSeq); i < len(j.events); i++ {
		evt := j.events[(j.oldest+i)%len(j.events)]
		if !watchMatches(watch, evt) {
			continue
		}
		resp.Events = append(resp.Events, evt)
		if uint32(len(resp.Events)) >= maxEvents {
			break
		}
	}
	return resp, nil
}

func (j *journalBroker) Ack(watchID, eventSeq uint64) (uint64, error) {
	return j.AckForSession(0, watchID, eventSeq)
}

func (j *journalBroker) AckForSession(sessionID, watchID, eventSeq uint64) (uint64, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	watch, ok := j.watches[watchID]
	if !ok {
		return 0, fmt.Errorf("watch not found")
	}
	if watch.OwnerSessionID != sessionID {
		return 0, errAccessDenied
	}
	latest := j.nextSeq.Load()
	if eventSeq > latest {
		return watch.AckedSeq, fmt.Errorf("ack sequence %d exceeds latest %d", eventSeq, latest)
	}
	if eventSeq > watch.AckedSeq {
		watch.AckedSeq = eventSeq
	}
	return watch.AckedSeq, nil
}

func (j *journalBroker) Resync(watchID uint64) (protocol.ResyncResp, error) {
	return j.ResyncForSession(0, watchID)
}

func (j *journalBroker) ResyncForSession(sessionID, watchID uint64) (protocol.ResyncResp, error) {
	watch, err := j.watchForSession(sessionID, watchID)
	if err != nil {
		return protocol.ResyncResp{}, err
	}
	// Start the replay boundary before walking. Changes during the walk
	// may be seen twice but cannot fall between the snapshot and the poll.
	seq := j.latestSeq()
	entries, err := j.backend.SnapshotSubtree(watch.NodeID, watch.Recursive)
	if err != nil {
		return protocol.ResyncResp{}, err
	}
	return protocol.ResyncResp{WatchID: watchID, SnapshotSeq: seq, Entries: entries}, nil
}

// requireResync leaves a gap in the sequence when the filesystem could not
// report a complete change set. New subscriptions start after the gap.
func (j *journalBroker) requireResync() {
	j.mu.Lock()
	j.nextSeq.Add(1)
	clear(j.events)
	j.events = j.events[:0]
	j.oldest = 0
	j.mu.Unlock()
	j.signalWaiters()
}

func (j *journalBroker) Append(event protocol.WatchEvent) {
	event.EventTime = protocol.NowRFC3339(j.now())
	if event.Name == "" && event.Path != "" {
		event.Name = filepath.Base(event.Path)
	}
	if event.OldName == "" && event.OldPath != "" {
		event.OldName = filepath.Base(event.OldPath)
	}
	j.mu.Lock()
	// The sequence has to be assigned under the lock. Assigning it first lets
	// a later call append a higher sequence ahead of an earlier one. Poll can
	// then deliver that higher sequence while latest, the tail, is still lower,
	// and Ack rejects it.
	event.EventSeq = j.nextSeq.Add(1)
	if len(j.events) < j.retention {
		j.events = append(j.events, event)
	} else {
		j.events[j.oldest] = event
		j.oldest = (j.oldest + 1) % j.retention
	}
	j.mu.Unlock()
	j.signalWaiters()
}

func (j *journalBroker) signalWaiters() {
	j.waitMu.Lock()
	defer j.waitMu.Unlock()
	if j.waitCh == nil {
		j.waitCh = make(chan struct{})
		return
	}
	select {
	case <-j.waitCh:
	default:
		close(j.waitCh)
	}
	j.waitCh = make(chan struct{})
}

func (j *journalBroker) PollWait(sessionID, watchID, afterSeq uint64, maxEvents uint32, wait time.Duration) (protocol.PollEventsResp, error) {
	deadline := time.Now().Add(wait)
	for {
		j.waitMu.Lock()
		ch := j.waitCh
		j.waitMu.Unlock()
		resp, err := j.PollForSession(sessionID, watchID, afterSeq, maxEvents)
		if err != nil || len(resp.Events) > 0 || resp.NeedsResync || wait <= 0 {
			return resp, err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return resp, nil
		}
		timer := time.NewTimer(remaining)
		select {
		case <-ch:
			timer.Stop()
		case <-timer.C:
			return j.PollForSession(sessionID, watchID, afterSeq, maxEvents)
		}
	}
}

func (j *journalBroker) watchByID(watchID uint64) (*watchSubscription, error) {
	return j.watchForSession(0, watchID)
}

func (j *journalBroker) watchForSession(sessionID, watchID uint64) (*watchSubscription, error) {
	j.mu.RLock()
	watch, ok := j.watches[watchID]
	var copyWatch watchSubscription
	if ok {
		copyWatch = *watch
	}
	j.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("watch not found")
	}
	if copyWatch.OwnerSessionID != sessionID {
		return nil, errAccessDenied
	}
	return &copyWatch, nil
}

func watchMatches(watch *watchSubscription, evt protocol.WatchEvent) bool {
	return pathMatchesWatch(watch.RelPath, watch.Recursive, evt.Path) || pathMatchesWatch(watch.RelPath, watch.Recursive, evt.OldPath)
}

func pathMatchesWatch(root string, recursive bool, path string) bool {
	if path == "" {
		return false
	}
	root = cleanEventPath(root)
	path = cleanEventPath(path)
	if root == "" {
		if recursive {
			return true
		}
		parent := cleanEventPath(filepath.ToSlash(filepath.Dir(path)))
		return parent == "." || parent == ""
	}
	if recursive {
		return path == root || strings.HasPrefix(path, root+"/")
	}
	if path == root {
		return true
	}
	parent := cleanEventPath(filepath.ToSlash(filepath.Dir(path)))
	return parent == root
}

func cleanEventPath(path string) string {
	path = filepath.ToSlash(path)
	path = strings.TrimPrefix(path, "./")
	if path == "." {
		return ""
	}
	return strings.Trim(path, "/")
}

func (j *journalBroker) Resubscribe(specs []protocol.ResubscribeSpec) ([]protocol.ResubscribeResult, error) {
	return j.ResubscribeForSession(0, specs)
}

func (j *journalBroker) ResubscribeForSession(sessionID uint64, specs []protocol.ResubscribeSpec) ([]protocol.ResubscribeResult, error) {
	results := make([]protocol.ResubscribeResult, 0, len(specs))
	for _, spec := range specs {
		results = append(results, j.resubscribeOne(sessionID, spec))
	}
	return results, nil
}

func (j *journalBroker) resubscribeOne(sessionID uint64, spec protocol.ResubscribeSpec) protocol.ResubscribeResult {
	// Concurrent retries on different connections must observe one replacement
	// and the last acknowledgement accepted for the old watch.
	j.mu.Lock()
	defer j.mu.Unlock()
	key := recoveredWatchKey{sessionID, spec.PreviousWatchID}
	if watch := j.watches[j.recoveredWatches[key]]; watch != nil && watch.OwnerSessionID == sessionID {
		return protocol.ResubscribeResult{PreviousWatchID: spec.PreviousWatchID, WatchID: watch.ID, StartSeq: watch.AckedSeq, AckedSeq: watch.AckedSeq}
	}
	old := j.watches[spec.PreviousWatchID]
	if old != nil && old.OwnerSessionID == sessionID {
		if spec.NodeID == 0 {
			spec.NodeID = old.NodeID
		}
		spec.AfterSeq = max(spec.AfterSeq, old.AckedSeq)
	}
	relPath, err := j.backend.RelPathByNodeID(spec.NodeID)
	if err != nil {
		return protocol.ResubscribeResult{PreviousWatchID: spec.PreviousWatchID, Error: err.Error()}
	}
	if old != nil && old.OwnerSessionID == sessionID {
		j.removeWatchLocked(old)
	}
	watchID := j.nextWatchID.Add(1)
	j.watches[watchID] = &watchSubscription{
		ID: watchID, recoveredFrom: spec.PreviousWatchID, OwnerSessionID: sessionID,
		NodeID: spec.NodeID, RelPath: relPath, Recursive: spec.Recursive, AckedSeq: spec.AfterSeq,
	}
	if spec.PreviousWatchID != 0 {
		j.recoveredWatches[key] = watchID
	}
	return protocol.ResubscribeResult{PreviousWatchID: spec.PreviousWatchID, WatchID: watchID, StartSeq: spec.AfterSeq, AckedSeq: spec.AfterSeq}
}

func (j *journalBroker) removeWatchLocked(watch *watchSubscription) {
	delete(j.watches, watch.ID)
	delete(j.recoveredWatches, recoveredWatchKey{watch.OwnerSessionID, watch.recoveredFrom})
}

func (j *journalBroker) UnsubscribeForSession(sessionID, watchID uint64) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	watch, ok := j.watches[watchID]
	if !ok {
		return fmt.Errorf("watch not found")
	}
	if watch.OwnerSessionID != sessionID {
		return errAccessDenied
	}
	j.removeWatchLocked(watch)
	return nil
}

func (j *journalBroker) CloseSession(sessionID uint64) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, watch := range j.watches {
		if watch.OwnerSessionID == sessionID {
			j.removeWatchLocked(watch)
		}
	}
}

func (j *journalBroker) CloseAll() {
	j.mu.Lock()
	clear(j.watches)
	clear(j.recoveredWatches)
	j.mu.Unlock()
}

func (j *journalBroker) MovePath(srcRel, dstRel string) {
	srcRel = cleanEventPath(srcRel)
	dstRel = cleanEventPath(dstRel)
	prefix := srcRel + "/"
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, watch := range j.watches {
		if watch.RelPath == srcRel || strings.HasPrefix(watch.RelPath, prefix) {
			watch.RelPath = dstRel + strings.TrimPrefix(watch.RelPath, srcRel)
		}
	}
}
