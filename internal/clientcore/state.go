package clientcore

import (
	"slices"
	"time"

	"developer-mount/internal/protocol"
)

type TrackedHandle struct {
	HandleID       uint64
	NodeID         uint64
	Writable       bool
	DeleteOnClose  bool
	LastKnownSize  int64
	LastWriteAt    time.Time
	LastFlushAt    time.Time
	LastTruncateAt time.Time
}

type TrackedDirCursor struct {
	DirCursorID uint64
	NodeID      uint64
}

type TrackedWatch struct {
	WatchID      uint64
	NodeID       uint64
	Recursive    bool
	LastAckedSeq uint64
	LastSeenSeq  uint64
}

type RecoverySnapshot struct {
	SessionID        uint64
	ClientInstanceID string
	Handles          []protocol.RecoverHandleSpec
	NodeIDs          []uint64
	Watches          []protocol.ResubscribeSpec
	DirCursors       []protocol.RecoverDirCursorSpec
}

func (s RuntimeState) clone() RuntimeState {
	clone := s
	clone.GrantedFeatures = append([]string(nil), s.GrantedFeatures...)
	clone.ServerCapabilities = append([]string(nil), s.ServerCapabilities...)
	clone.TrackedHandles = make(map[uint64]TrackedHandle, len(s.TrackedHandles))
	for id, handle := range s.TrackedHandles {
		clone.TrackedHandles[id] = handle
	}
	clone.TrackedDirCursors = make(map[uint64]TrackedDirCursor, len(s.TrackedDirCursors))
	for id, cursor := range s.TrackedDirCursors {
		clone.TrackedDirCursors[id] = cursor
	}
	clone.TrackedWatches = make(map[uint64]TrackedWatch, len(s.TrackedWatches))
	for id, watch := range s.TrackedWatches {
		clone.TrackedWatches[id] = watch
	}
	clone.TrackedNodes = make(map[uint64]struct{}, len(s.TrackedNodes))
	for id := range s.TrackedNodes {
		clone.TrackedNodes[id] = struct{}{}
	}
	return clone
}

func (s RuntimeState) recoverySnapshot(sessionID uint64) RecoverySnapshot {
	handleIDs := make([]uint64, 0, len(s.TrackedHandles))
	for handleID := range s.TrackedHandles {
		handleIDs = append(handleIDs, handleID)
	}
	slices.Sort(handleIDs)
	handles := make([]protocol.RecoverHandleSpec, 0, len(handleIDs))
	for _, handleID := range handleIDs {
		handle := s.TrackedHandles[handleID]
		handles = append(handles, protocol.RecoverHandleSpec{
			PreviousHandleID: handle.HandleID,
			NodeID:           handle.NodeID,
			Writable:         handle.Writable,
			DeleteOnClose:    handle.DeleteOnClose,
		})
	}

	nodeIDs := make([]uint64, 0, len(s.TrackedNodes))
	for nodeID := range s.TrackedNodes {
		nodeIDs = append(nodeIDs, nodeID)
	}
	slices.Sort(nodeIDs)

	watchIDs := make([]uint64, 0, len(s.TrackedWatches))
	for watchID := range s.TrackedWatches {
		watchIDs = append(watchIDs, watchID)
	}
	slices.Sort(watchIDs)
	watches := make([]protocol.ResubscribeSpec, 0, len(watchIDs))
	for _, watchID := range watchIDs {
		watch := s.TrackedWatches[watchID]
		watches = append(watches, protocol.ResubscribeSpec{
			PreviousWatchID: watch.WatchID,
			NodeID:          watch.NodeID,
			Recursive:       watch.Recursive,
			AfterSeq:        watch.LastAckedSeq,
		})
	}

	cursorIDs := make([]uint64, 0, len(s.TrackedDirCursors))
	for cursorID := range s.TrackedDirCursors {
		cursorIDs = append(cursorIDs, cursorID)
	}
	slices.Sort(cursorIDs)
	cursors := make([]protocol.RecoverDirCursorSpec, 0, len(cursorIDs))
	for _, cursorID := range cursorIDs {
		cursor := s.TrackedDirCursors[cursorID]
		cursors = append(cursors, protocol.RecoverDirCursorSpec{
			PreviousDirCursorID: cursor.DirCursorID,
			NodeID:              cursor.NodeID,
		})
	}

	return RecoverySnapshot{
		SessionID:        sessionID,
		ClientInstanceID: s.ClientInstanceID,
		Handles:          handles,
		NodeIDs:          nodeIDs,
		Watches:          watches,
		DirCursors:       cursors,
	}
}

// Bound the optional browsing history. Live handles, cursors and watches
// have separate recovery records and are never evicted by a directory walk.
const maxTrackedNodes = 4 * protocol.MaxRecoveryItems

func (s *RuntimeState) rememberNode(id uint64) {
	if id == 0 {
		return
	}
	if _, exists := s.TrackedNodes[id]; exists {
		return
	}
	if len(s.TrackedNodes) >= maxTrackedNodes {
		clear(s.TrackedNodes)
		s.TrackedNodes[1] = struct{}{}
	}
	s.TrackedNodes[id] = struct{}{}
}

func (c *Client) trackNodeIDs(nodeIDs ...uint64) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	for _, nodeID := range nodeIDs {
		c.state.rememberNode(nodeID)
	}
}

func (c *Client) updateHandle(handle TrackedHandle) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.state.TrackedHandles[handle.HandleID] = handle
	c.state.rememberNode(handle.NodeID)
}

func (c *Client) setHandleDeleteOnClose(handleID uint64, enabled bool) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	handle, ok := c.state.TrackedHandles[handleID]
	if !ok {
		return
	}
	handle.DeleteOnClose = enabled
	c.state.TrackedHandles[handleID] = handle
}

func (c *Client) markHandleWrite(handleID uint64, size int64) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	handle, ok := c.state.TrackedHandles[handleID]
	if !ok {
		return
	}
	handle.LastKnownSize = size
	handle.LastWriteAt = time.Now().UTC()
	c.state.TrackedHandles[handleID] = handle
}

func (c *Client) markHandleFlush(handleID uint64) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	handle, ok := c.state.TrackedHandles[handleID]
	if !ok {
		return
	}
	handle.LastFlushAt = time.Now().UTC()
	c.state.TrackedHandles[handleID] = handle
}

func (c *Client) markHandleTruncate(handleID uint64, size int64) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	handle, ok := c.state.TrackedHandles[handleID]
	if !ok {
		return
	}
	handle.LastKnownSize = size
	handle.LastTruncateAt = time.Now().UTC()
	c.state.TrackedHandles[handleID] = handle
}

func (c *Client) removeHandle(handleID uint64) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	delete(c.state.TrackedHandles, handleID)
}

func (c *Client) updateDirCursor(cursor TrackedDirCursor) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.state.TrackedDirCursors[cursor.DirCursorID] = cursor
	c.state.rememberNode(cursor.NodeID)
}

func (c *Client) removeDirCursor(dirCursorID uint64) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	delete(c.state.TrackedDirCursors, dirCursorID)
}

func (c *Client) updateWatch(watch TrackedWatch) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.state.TrackedWatches[watch.WatchID] = watch
	c.state.rememberNode(watch.NodeID)
}

func (c *Client) removeWatch(watchID uint64) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	delete(c.state.TrackedWatches, watchID)
}

func (c *Client) markWatchSeen(watchID, latestSeq uint64) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	watch, ok := c.state.TrackedWatches[watchID]
	if !ok {
		return
	}
	watch.LastSeenSeq = max(watch.LastSeenSeq, latestSeq)
	c.state.TrackedWatches[watchID] = watch
}

func (c *Client) markWatchAcked(watchID, ackedSeq uint64) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	watch, ok := c.state.TrackedWatches[watchID]
	if !ok {
		return
	}
	watch.LastAckedSeq = max(watch.LastAckedSeq, ackedSeq)
	watch.LastSeenSeq = max(watch.LastSeenSeq, ackedSeq)
	c.state.TrackedWatches[watchID] = watch
}

func (c *Client) applyRecoveredHandles(results []protocol.RecoverHandleResult) {
	c.applyRecoveredHandlesWithSpecs(results, nil)
}

func (c *Client) applyRecoveredHandlesWithSpecs(results []protocol.RecoverHandleResult, specs []protocol.RecoverHandleSpec) {
	specByPrevious := make(map[uint64]protocol.RecoverHandleSpec, len(specs))
	for _, spec := range specs {
		specByPrevious[spec.PreviousHandleID] = spec
	}
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	for _, result := range results {
		previous, hadPrevious := c.state.TrackedHandles[result.PreviousHandleID]
		if result.PreviousHandleID != 0 {
			delete(c.state.TrackedHandles, result.PreviousHandleID)
		}
		if result.Error != "" || result.HandleID == 0 {
			continue
		}
		writable := previous.Writable
		if !hadPrevious {
			if spec, ok := specByPrevious[result.PreviousHandleID]; ok {
				writable = spec.Writable
				previous.DeleteOnClose = spec.DeleteOnClose
			} else {
				writable = lookupRecoveredWritable(result.NodeID, c.state.TrackedHandles)
			}
		}
		c.state.TrackedHandles[result.HandleID] = TrackedHandle{
			HandleID:      result.HandleID,
			NodeID:        result.NodeID,
			Writable:      writable,
			DeleteOnClose: result.DeleteOnClose || previous.DeleteOnClose,
			LastKnownSize: result.Size,
		}
		c.state.rememberNode(result.NodeID)
	}
}

func lookupRecoveredWritable(nodeID uint64, handles map[uint64]TrackedHandle) bool {
	for _, handle := range handles {
		if handle.NodeID == nodeID {
			return handle.Writable
		}
	}
	return false
}

func (c *Client) applyResubscribedWatches(results []protocol.ResubscribeResult) {
	c.applyResubscribedWatchesWithSpecs(results, nil)
}

func (c *Client) applyResubscribedWatchesWithSpecs(results []protocol.ResubscribeResult, specs []protocol.ResubscribeSpec) {
	specByPrevious := make(map[uint64]protocol.ResubscribeSpec, len(specs))
	for _, spec := range specs {
		specByPrevious[spec.PreviousWatchID] = spec
	}
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	for _, result := range results {
		previous, ok := c.state.TrackedWatches[result.PreviousWatchID]
		if ok {
			delete(c.state.TrackedWatches, result.PreviousWatchID)
		}
		if !ok {
			if spec, found := specByPrevious[result.PreviousWatchID]; found {
				previous = TrackedWatch{
					WatchID:      result.PreviousWatchID,
					NodeID:       spec.NodeID,
					Recursive:    spec.Recursive,
					LastAckedSeq: spec.AfterSeq,
					LastSeenSeq:  spec.AfterSeq,
				}
			}
		}
		if result.Error != "" || result.WatchID == 0 {
			continue
		}
		c.state.TrackedWatches[result.WatchID] = TrackedWatch{
			WatchID:      result.WatchID,
			NodeID:       previous.NodeID,
			Recursive:    previous.Recursive,
			LastAckedSeq: max(previous.LastAckedSeq, result.AckedSeq),
			LastSeenSeq:  max(previous.LastSeenSeq, result.StartSeq),
		}
		c.state.rememberNode(previous.NodeID)
	}
}

func (c *Client) applyRevalidatedNodes(entries []protocol.RevalidateEntry) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	for _, entry := range entries {
		if !entry.Exists || entry.Error != "" {
			delete(c.state.TrackedNodes, entry.NodeID)
			continue
		}
		c.state.rememberNode(entry.NodeID)
		c.state.rememberNode(entry.Entry.ParentNodeID)
	}
}

func (c *Client) applyRecoveredDirCursors(results []protocol.RecoverDirCursorResult) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	for _, result := range results {
		delete(c.state.TrackedDirCursors, result.PreviousDirCursorID)
		if result.Error != "" || result.DirCursorID == 0 {
			continue
		}
		c.state.TrackedDirCursors[result.DirCursorID] = TrackedDirCursor{
			DirCursorID: result.DirCursorID,
			NodeID:      result.NodeID,
		}
		c.state.rememberNode(result.NodeID)
	}
}

func (c *Client) setHeartbeatResult(err error) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.state.LastHeartbeatAt = time.Now().UTC()
	if err != nil {
		c.state.LastHeartbeatError = err.Error()
		return
	}
	c.state.LastHeartbeatError = ""
}
