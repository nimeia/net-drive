package integration

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"developer-mount/internal/clientcore"
	"developer-mount/internal/mountcore"
	"developer-mount/internal/protocol"
	"developer-mount/internal/server"
)

func startLifecycleClient(t *testing.T, root string, lease uint32) (*clientcore.Client, *server.Server, chan error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := server.New(ln.Addr().String())
	s.AuthToken = testAuthToken
	s.RootPath = root
	s.DisableWatch = true
	ch := make(chan error, 1)
	go func() { ch <- s.Serve(ln) }()
	t.Cleanup(func() { s.Close() })
	c := clientcore.New(s.Addr)
	t.Cleanup(func() { c.Close() })
	if err := c.Connect(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Hello(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Auth(testAuthToken); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateSession("lifecycle-test", lease); err != nil {
		t.Fatal(err)
	}
	return c, s, ch
}

func TestServerShutdownDisconnectsExistingClient(t *testing.T) {
	c, s, done := startLifecycleClient(t, t.TempDir(), 30)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown timeout")
	}
	c.RequestTimeout = time.Second
	if _, err := c.GetAttr(c.RootNodeID); err == nil {
		t.Errorf("GetAttr still succeeds after Serve has returned")
	}
}

func TestScheduledTLSRecoveryReusesLocalAddress(t *testing.T) {
	t.Run("relay disconnect", func(t *testing.T) { checkScheduledTLSRecovery(t, false) })
	t.Run("UDP disconnect and workspace re-registration", func(t *testing.T) { checkScheduledTLSRecovery(t, true) })
}

func checkScheduledTLSRecovery(t *testing.T, dropPeer bool) {
	srvAddr, clientTLS := startTLSWorkspace(t)
	svc, schedAddr := startScheduler(t)
	udp := []string{"127.0.0.1:1"}
	if dropPeer {
		udp = nil
	}
	registration := registerWorkspace(t, schedAddr, "resume", srvAddr, []string{}, udp)
	endpoint := openClientEndpoint(t, schedAddr, "resume", nil, udp, svc)
	c, original := exchangeSession(t, endpoint.Addr, clientTLS, "resume")
	defer c.Close()
	created, err := c.Create(c.RootNodeID, "active.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write(created.HandleID, 0, []byte("saved")); err != nil {
		t.Fatal(err)
	}
	// Break the transport beneath the RPC layer. The failed request must
	// wake maintenance before the next scheduled heartbeat (10 seconds).
	if dropPeer {
		if svc.PeerBytes() == 0 || svc.RelayBytes() != 0 {
			t.Fatal("initial session did not use UDP")
		}
		if err := registration.Close(); err != nil {
			t.Fatal(err)
		}
		// Make UDP available again. The recovery dial must still avoid
		// retrying the broken path for this session.
		registerWorkspace(t, schedAddr, "resume", srvAddr, []string{}, nil)
	} else if err := c.Conn.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Heartbeat(); err == nil {
		t.Fatal("heartbeat on broken transport succeeded")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	var restored clientcore.RecoveryReport
	err = c.MaintainSession(ctx, clientcore.MaintenanceOptions{
		AuthToken: testAuthToken, RetryDelay: 20 * time.Millisecond,
		OnRecovered: func(r clientcore.RecoveryReport) error {
			restored = r
			cancel()
			return nil
		},
	})
	if err != nil || restored.Recreated || restored.SessionID != original || len(restored.Handles) != 1 {
		t.Fatalf("recovery = %+v, err = %v", restored, err)
	}
	id := restored.Handles[0].HandleID
	defer c.CloseHandle(id)
	read, err := c.Read(id, 0, 5)
	if err != nil || string(read.Data) != "saved" {
		t.Fatalf("read after recovery = %q, %v", read.Data, err)
	}
	if svc.RelayBytes() == 0 {
		t.Fatal("recovery did not use a new relay")
	}
	rejectUsedTicket(t, schedAddr, endpoint.Ticket)
}

func TestServerRestartInvalidatesWritableHandles(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "b.txt"), []byte("B"), 0644); err != nil {
		t.Fatal(err)
	}
	c, s, done := startLifecycleClient(t, root, 3)
	m := mountcore.New(c, mountcore.Options{RootNodeID: c.RootNodeID})
	h, err := m.OpenWrite("/b.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("A"), 0644); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", c.Addr)
	if err != nil {
		t.Fatal(err)
	}
	s2 := server.New(c.Addr)
	s2.AuthToken = testAuthToken
	s2.RootPath = root
	s2.DisableWatch = true
	defer s2.Close()
	go func() { done <- s2.Serve(ln) }()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	recovered := false
	err = c.MaintainSession(ctx, clientcore.MaintenanceOptions{AuthToken: testAuthToken, RetryDelay: 20 * time.Millisecond, OnRecovered: func(r clientcore.RecoveryReport) error {
		if !r.Recreated || len(r.Handles) != 0 {
			t.Fatalf("unexpected recovery report: %+v", r)
		}
		m.ApplyRecovery(r)
		recovered = true
		cancel()
		return nil
	}})
	if !recovered || err != nil {
		t.Fatalf("recovered=%v err=%v", recovered, err)
	}

	if _, err := m.Write(h.HandleID, 0, []byte("X")); !errors.Is(err, mountcore.ErrInvalidHandle) {
		t.Fatalf("write on stale handle error = %v", err)
	}
	reopened, err := m.OpenWrite("/b.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(reopened.HandleID)
	data, err := m.Read(reopened.HandleID, 0, 1)
	if err != nil || string(data.Data) != "B" {
		t.Fatalf("reopened data = %q, err = %v", data.Data, err)
	}
	if err := c.FlushWritableHandles(); err != nil {
		t.Fatal(err)
	}
	state := c.SnapshotState()
	if len(state.TrackedHandles) != 1 || state.TrackedHandles[reopened.RemoteHandleID].LastFlushAt.IsZero() {
		t.Fatalf("writable handles after flush = %+v", state.TrackedHandles)
	}
}

func TestRevalidateSplitsAtProtocolLimit(t *testing.T) {
	c, _, _ := startLifecycleClient(t, t.TempDir(), 30)
	nodes := make([]uint64, protocol.MaxRecoveryItems+1)
	// Unmapped IDs are cheap to revalidate. Keep the real root in the final batch.
	for i := range nodes {
		nodes[i] = uint64(i + 2)
	}
	nodes[len(nodes)-1] = c.RootNodeID
	result, err := c.RevalidateNodes(nodes)
	if err != nil || len(result.Entries) != len(nodes) {
		t.Fatalf("revalidated %d of %d: %v", len(result.Entries), len(nodes), err)
	}
	for i, entry := range result.Entries {
		if entry.NodeID != nodes[i] || entry.Exists != (i == len(nodes)-1) {
			t.Fatalf("entry %d = %+v", i, entry)
		}
	}
}
