package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"developer-mount/internal/clientcore"
	"developer-mount/internal/mountcore"
	"developer-mount/internal/schedule"
)

func TestScheduledInterruptedRelayWriteRecoversOnUDP(t *testing.T) {
	const id = "switch-network"
	bridge, tlsConfig := startTLSWorkspace(t)
	svc, scheduler := startSchedulerWithLimits(t, schedule.RelayLimits{BytesPerSecond: 128 << 10, MaxSessions: 1})
	relay := registerWorkspace(t, scheduler, id, bridge, []string{}, []string{})
	ep := openClientEndpoint(t, scheduler, id, nil, nil, svc)
	cli, session := exchangeSession(t, ep.Addr, tlsConfig, id)
	defer cli.Close()
	m := mountcore.New(cli, mountcore.Options{RootNodeID: cli.RootNodeID})
	f, err := m.Create("/switch.bin", false)
	if err != nil {
		t.Fatal(err)
	}
	if q := ep.Quality(); q.Via != "relay" || q.Active != 1 {
		t.Fatalf("initial route = %+v", q)
	}

	var confirmed []byte
	appendAndFlush := func(data []byte) {
		t.Helper()
		w, err := m.Write(f.HandleID, int64(len(confirmed)), data)
		if err != nil || w.BytesWritten != len(data) {
			t.Fatalf("write = %+v, error %v", w, err)
		}
		if err := m.Flush(f.HandleID); err != nil {
			t.Fatal(err)
		}
		confirmed = append(confirmed, data...)
	}
	verify := func() {
		t.Helper()
		r, err := m.Read(f.HandleID, 0, uint32(len(confirmed)+1))
		if err != nil || !r.EOF || !bytes.Equal(r.Data, confirmed) {
			t.Fatalf("expected only %d confirmed bytes, read %d, eof=%t, err=%v", len(confirmed), len(r.Data), r.EOF, err)
		}
	}
	appendAndFlush(transferPayload(8 << 10))

	// Interrupt the TLS stream after actual relay progress. The pacing limit
	// leaves ample room to stop before the complete request can reach disk.
	const interruptedSize = 1 << 20
	before := svc.RelayBytes()
	written := make(chan error, 1)
	go func() {
		_, err := m.Write(f.HandleID, 0, bytes.Repeat([]byte{0xff}, interruptedSize))
		written <- err
	}()
	for svc.RelayBytes()-before < 8192 {
		select {
		case err := <-written:
			t.Fatalf("write ended before cut: %v", err)
		case <-time.After(5 * time.Millisecond):
		}
	}
	if err := relay.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-written; err == nil {
		t.Fatal("interrupted write succeeded")
	}
	if idle := waitForIdleRoute(t, ep); idle.UploadBytesPerSec != 0 || idle.DownloadBytesPerSec != 0 {
		t.Fatal("disconnected endpoint retained the relay's live rates")
	}
	if forwarded := svc.RelayBytes() - before; forwarded >= interruptedSize {
		t.Fatalf("expected a partial request, forwarded %d bytes", forwarded)
	}

	// Maintenance must see the unavailable workspace and retry through the
	// same local endpoint. Re-register only after observing an offline dial.
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	var report clientcore.RecoveryReport
	var maintenanceErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		maintenanceErr = cli.MaintainSession(ctx, clientcore.MaintenanceOptions{
			AuthToken: testAuthToken, RetryDelay: 20 * time.Millisecond,
			OnRecovered: func(r clientcore.RecoveryReport) error {
				report = r
				cancel()
				return nil
			},
		})
	}()
	defer func() { cancel(); <-done }()
	for !slices.ContainsFunc(svc.Snapshot().Events, func(e schedule.Event) bool {
		return e.Kind == "miss" && e.WorkspaceID == id
	}) {
		select {
		case <-done:
			t.Fatalf("maintenance stopped before offline retry: %v", maintenanceErr)
		case <-time.After(5 * time.Millisecond):
		}
	}
	if _, err := m.Write(f.HandleID, 0, []byte("offline")); !errors.Is(err, clientcore.ErrNotConnected) {
		t.Fatalf("write while offline: %v", err)
	}
	registerWorkspace(t, scheduler, id, bridge, []string{}, nil)
	<-done
	if maintenanceErr != nil || report.Recreated || session != report.SessionID || len(report.Handles) != 1 ||
		report.Handles[0].PreviousHandleID != f.RemoteHandleID || report.Handles[0].Size != int64(len(confirmed)) {
		t.Fatalf("unexpected recovery %+v, err=%v", report, maintenanceErr)
	}
	m.ApplyRecovery(report)
	verify()
	appendAndFlush([]byte("saved after switching to UDP"))
	verify()
	if err := m.Close(f.HandleID); err != nil {
		t.Fatal(err)
	}
	q := ep.Quality()
	if q.Via != "udp" || q.Active != 1 || q.Switches != 1 || svc.PeerBytes() == 0 || svc.Snapshot().Relay.InUse != 0 {
		t.Fatalf("unexpected recovered route %+v, relay=%+v", q, svc.Snapshot().Relay)
	}
	checkRecoveredRouteJSON(t, q, svc.Snapshot(), id)
}

// One diagnostics snapshot taken after recovery should explain the entire
// interruption, even if it occurred between desktop status polls.
func checkRecoveredRouteJSON(t *testing.T, q schedule.RouteQuality, scheduler schedule.Snapshot, workspaceID string) {
	t.Helper()
	data, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"127.0.0.1", workspaceID, "switch.bin", testAuthToken, "relay-registration-credential"} {
		if bytes.Contains(data, []byte(private)) {
			t.Fatal("route diagnostics exposed a private connection or workspace value")
		}
	}
	for _, session := range scheduler.Sessions {
		if bytes.Contains(data, []byte(session.Ticket)) {
			t.Fatal("route diagnostics exposed a scheduler ticket")
		}
	}
	var route struct {
		Upload   int64                 `json:"uploadBytesPerSec"`
		Download int64                 `json:"downloadBytesPerSec"`
		History  []schedule.RouteEvent `json:"history"`
	}
	if err := json.Unmarshal(data, &route); err != nil {
		t.Fatal(err)
	}
	h := route.History
	if len(h) < 4 || len(h) > 24 {
		t.Fatalf("expected selection, disconnect, offline retry and switch, got %d events", len(h))
	}
	if route.Upload <= 0 || route.Download <= 0 {
		t.Fatalf("missing live traffic rates after recovery: %+v", route)
	}
	last := h[len(h)-1]
	if h[0].Kind != "selected" || h[0].Via != "relay" ||
		h[1].Kind != "disconnected" || h[1].Via != "relay" || h[1].Reason != "relay_disconnected" ||
		last.Kind != "switched" || last.From != "relay" || last.Via != "udp" || last.SetupMS != q.SetupMS {
		t.Fatalf("unexpected transition history: %+v", h)
	}
	for i, event := range h {
		if event.At.IsZero() || (i > 0 && event.At.Before(h[i-1].At)) {
			t.Fatalf("invalid or out-of-order timestamp at event %d", i)
		}
		if i >= 2 && i < len(h)-1 && (event.Kind != "failed" || event.Reason != "workspace_offline") {
			t.Fatalf("unexpected offline retry: %+v", event)
		}
	}
}
