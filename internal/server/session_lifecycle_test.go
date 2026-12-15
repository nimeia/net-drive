package server

import (
	"net"
	"testing"
	"time"

	"developer-mount/internal/protocol"
	"developer-mount/internal/transport"
)

func TestSessionExpirationBoundary(t *testing.T) {
	srv := New("")
	m := srv.SessionManager
	now := time.Now()
	s := m.Create("developer", "client", 30, now)
	if _, _, active := m.ValidateActive(s.ID, s.ExpiresAt); active || srv.SnapshotStatus(s.ExpiresAt).Runtime.ActiveSessions != 0 {
		t.Error("session still active at lease expiry")
	}
	if _, _, active, _ := m.Resume(s.ID, s.ClientInstanceID, s.ExpiresAt); active {
		t.Error("resume renewed an expired lease")
	}
	other := m.Create("developer", "other", 30, now)
	if _, _, active := m.Heartbeat(other.ID, other.ExpiresAt); active {
		t.Error("heartbeat renewed an expired lease")
	}
	m.MarkExpiredForCleanup(s.ExpiresAt.Add(time.Minute))
	// A heartbeat may have sampled the time before a concurrent cleanup.
	if _, _, active := m.Heartbeat(s.ID, now); active {
		t.Error("delayed heartbeat revived a cleaned session")
	}
}

func TestSessionDelayedRenewalsKeepLatestExpiry(t *testing.T) {
	m := NewSessionManager()
	now := time.Now()
	s := m.Create("developer", "client", 30, now)
	resumed, _, _, _ := m.Resume(s.ID, s.ClientInstanceID, now.Add(20*time.Second))
	// Requests on the old connection may have sampled time before resume.
	heartbeat, _, active := m.Heartbeat(s.ID, now.Add(10*time.Second))
	if !active || !heartbeat.ExpiresAt.Equal(resumed.ExpiresAt) {
		t.Errorf("late heartbeat changed expiry from %v to %v", resumed.ExpiresAt, heartbeat.ExpiresAt)
	}
	retry, _, active, _ := m.Resume(s.ID, s.ClientInstanceID, now.Add(5*time.Second))
	if !active || !retry.ExpiresAt.Equal(resumed.ExpiresAt) {
		t.Errorf("late resume changed expiry from %v to %v", resumed.ExpiresAt, retry.ExpiresAt)
	}
}

func TestSessionCleanupWaitsForInFlightOpenDir(t *testing.T) {
	srv := New("")
	b, err := newMetadataBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv.Backend = b
	now := time.Now()
	srv.Now = func() time.Time { return now }
	m := srv.SessionManager
	s := m.Create("developer", "client", 30, now)
	later := s.ExpiresAt.Add(2 * time.Hour)
	// Expire the session during the directory snapshot, before OpenDir
	// publishes its cursor. Even the retention deadline may have elapsed.
	checked := false
	b.now = func() time.Time {
		checked = true
		if ids := m.MarkExpiredForCleanup(later); len(ids) > 0 {
			t.Errorf("scheduled cleanup before publishing the cursor: %v", ids)
		}
		return now
	}
	conn, peer := net.Pipe()
	defer peer.Close()
	state := connectionState{authenticated: true, principalID: s.PrincipalID, sessionID: s.ID}
	header := protocol.Header{Channel: protocol.ChannelMetadata, Opcode: protocol.OpcodeOpenDirReq, Flags: protocol.FlagRequest, SessionID: s.ID}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer conn.Close()
		srv.dispatch(conn, &state, header, []byte(`{"node_id":1}`))
	}()
	resp, _, err := transport.DecodeFrame(peer)
	<-done
	if err != nil || resp.Opcode != protocol.OpcodeOpenDirResp || !checked {
		t.Fatalf("OpenDir: header=%+v, err=%v, cleanup checked=%v", resp, err, checked)
	}
	for _, id := range m.MarkExpiredForCleanup(later) {
		b.CloseSession(id)
	}
	if _, _, cursors := b.ObjectCounts(); cursors != 0 {
		t.Errorf("%d cursors still live after cleanup", cursors)
	}
	if total, _ := m.Counts(); total != 0 {
		t.Errorf("%d sessions retained beyond the retention deadline", total)
	}
}

func TestSessionRepeatedRecoveryAndExpiry(t *testing.T) {
	b, err := newMetadataBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer b.CloseAll()
	j := newJournalBroker(b, time.Now, 8)
	now := time.Now()
	m := NewSessionManager()
	s := m.Create("developer", "client", 30, now)
	node, handle, err := b.CreateFileForSession(s.ID, b.RootNodeID(), "example.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	cursor, err := b.OpenDirForSession(s.ID, b.RootNodeID())
	if err != nil {
		t.Fatal(err)
	}
	watch, _, err := j.SubscribeForSession(s.ID, b.RootNodeID(), true)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate over an hour of repeated reconnects, each within the lease.
	for round := range 256 {
		now = now.Add(20 * time.Second)
		if _, _, active, _ := m.Resume(s.ID, s.ClientInstanceID, now); !active {
			t.Fatalf("round %d: session expired", round)
		}
		handle, _, err = b.RecoverFileHandleForSession(s.ID, handle, node.NodeID, true, false)
		if err != nil {
			t.Fatal(err)
		}
		cursor, err = b.RecoverDirCursorForSession(s.ID, cursor, b.RootNodeID())
		if err != nil {
			t.Fatal(err)
		}
		result, err := j.ResubscribeForSession(s.ID, []protocol.ResubscribeSpec{{PreviousWatchID: watch, Recursive: true}})
		if err != nil || len(result) != 1 || result[0].WatchID == 0 {
			t.Fatalf("resubscribe: %+v, %v", result, err)
		}
		watch = result[0].WatchID
		if len(b.handles) != 1 || len(b.cursors) != 1 || len(j.watches) != 1 ||
			len(b.recoveredHandles) != 1 || len(b.recoveredCursors) != 1 || len(j.recoveredWatches) != 1 {
			t.Fatalf("round %d: resources or recovery records accumulated", round)
		}
	}
	if _, _, err := b.WriteFileForSession(s.ID, handle, 0, []byte("saved")); err != nil {
		t.Fatal(err)
	}
	if page, err := b.ReadDirForSession(s.ID, cursor, 0, 1); err != nil || len(page.Entries) != 1 {
		t.Fatalf("resumed directory: %+v, %v", page, err)
	}
	now = now.Add(31 * time.Second)
	for _, id := range m.MarkExpiredForCleanup(now) {
		b.CloseSession(id)
		j.CloseSession(id)
	}
	if len(b.handles)+len(b.cursors)+len(j.watches)+len(b.recoveredHandles)+len(b.recoveredCursors)+len(j.recoveredWatches) != 0 {
		t.Fatal("expired session retained resources or recovery records")
	}
	if ids := m.MarkExpiredForCleanup(now.Add(2 * time.Hour)); len(ids) != 0 {
		t.Fatalf("repeated cleanup: %v", ids)
	}
}
