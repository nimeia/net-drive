package integration

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"

	"developer-mount/internal/clientcore"
	"developer-mount/internal/mountcore"
	"developer-mount/internal/schedule"
)

var (
	scheduleSoak    = flag.Duration("schedule-soak", 0, "minimum duration of the scheduled TLS recovery test (default two disconnects)")
	scheduleClients = flag.Int("schedule-clients", 2, "concurrent mounts in the scheduled TLS recovery test")
)

type soakMount struct {
	ep                               *schedule.Endpoint
	client                           *clientcore.Client
	mount                            *mountcore.Mount
	session, file, dir, watch, after uint64
	payload                          []byte
}

func (m *soakMount) verify() error {
	got, err := m.mount.Read(m.file, 0, uint32(len(m.payload)))
	if err != nil {
		return err
	}
	if !bytes.Equal(got.Data, m.payload) {
		return errors.New("previously flushed file contents changed")
	}
	return nil
}

// Reuse the original mount handles. Always read the last confirmed write
// before overwriting it, including immediately after a transport failure.
func (m *soakMount) exercise(round int) error {
	if round > 1 {
		if err := m.verify(); err != nil {
			return err
		}
	}
	binary.LittleEndian.PutUint64(m.payload, uint64(round))
	w, err := m.mount.Write(m.file, 0, m.payload)
	if err != nil {
		return err
	}
	if w.BytesWritten != len(m.payload) {
		return fmt.Errorf("short write: %d bytes", w.BytesWritten)
	}
	return m.mount.Flush(m.file)
}

func (m *soakMount) recover(ctx context.Context) error {
	if _, err := m.client.Heartbeat(); err == nil {
		return errors.New("broken transport still answered heartbeat")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var report clientcore.RecoveryReport
	err := m.client.MaintainSession(ctx, clientcore.MaintenanceOptions{
		AuthToken: testAuthToken, RetryDelay: 20 * time.Millisecond,
		OnRecovered: func(r clientcore.RecoveryReport) error {
			report = r
			cancel()
			return nil
		},
	})
	if err != nil {
		return err
	}
	if report.Recreated || report.SessionID != m.session || len(report.Handles) != 1 ||
		len(report.DirCursors) != 1 || len(report.Watches) != 1 || report.Watches[0].PreviousWatchID != m.watch {
		return fmt.Errorf("incomplete recovery for session %d: %+v", m.session, report)
	}
	m.mount.ApplyRecovery(report)
	page, err := m.mount.ReadDirectory(m.dir, 0, 1)
	if err != nil || len(page.Entries) != 1 {
		return fmt.Errorf("recovered directory read: entries=%d, error=%v", len(page.Entries), err)
	}
	m.watch = report.Watches[0].WatchID
	return m.poll()
}

func (m *soakMount) poll() error {
	events, err := m.client.PollEvents(m.watch, m.after, 1024)
	if err != nil || events.NeedsResync || len(events.Events) == 0 {
		return fmt.Errorf("poll watch: events=%d, resync=%t, error=%v", len(events.Events), events.NeedsResync, err)
	}
	m.after = events.Events[len(events.Events)-1].EventSeq
	_, err = m.client.AckEvents(m.watch, m.after)
	return err
}

func TestScheduledTLSMountSoak(t *testing.T) {
	if *scheduleClients < 1 || *scheduleClients > 16 || *scheduleSoak < 0 {
		t.Fatal("expected 1..16 clients and non-negative duration")
	}
	srv, clientTLS := startTLSFileServer(t)
	svc, addr := startSchedulerWithLimits(t, schedule.RelayLimits{MaxSessions: *scheduleClients})
	cfg := schedule.JoinConfig{
		WorkspaceID: "scheduled-soak", SchedAddr: addr, BridgeAddr: srv.Addr,
		Credential: "soak-registration", AdvertiseTCP: []string{},
	}
	register := func() *schedule.Endpoint {
		ep, err := schedule.ServeWorkspace(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		return ep
	}
	registration := register()
	defer func() { _ = registration.Close() }()
	mounts := make([]*soakMount, *scheduleClients)
	for i := range mounts {
		ep := openClientEndpoint(t, addr, cfg.WorkspaceID, nil, nil, svc)
		name := fmt.Sprintf("soak-%d", i)
		cli, session := exchangeSession(t, ep.Addr, clientTLS.Clone(), name)
		t.Cleanup(func() { _ = cli.Close() })
		m := mountcore.New(cli, mountcore.Options{RootNodeID: cli.RootNodeID})
		f, err := m.Create("/"+name, false)
		if err != nil {
			t.Fatal(err)
		}
		mounts[i] = &soakMount{ep: ep, client: cli, mount: m, session: session, file: f.HandleID,
			payload: bytes.Repeat([]byte{byte(i + 1)}, 4096)}
	}
	for _, m := range mounts {
		dir, err := m.mount.OpenDirectory("/")
		if err != nil {
			t.Fatal(err)
		}
		w, err := m.client.Subscribe(m.client.RootNodeID, true)
		if err != nil {
			t.Fatal(err)
		}
		m.dir, m.watch, m.after = dir.HandleID, w.WatchID, w.StartSeq
	}

	start := time.Now()
	end := start.Add(*scheduleSoak)
	var rounds, drops int
	sample := func(want int) {
		t.Helper()
		// Teardown of the previous splice and server worker is asynchronous.
		deadline := time.Now().Add(3 * time.Second)
		for {
			stats, snap := srv.SnapshotStatus(time.Now()).Runtime, svc.Snapshot()
			active, relays := 0, 0
			for _, m := range mounts {
				q := m.ep.Quality()
				active += q.Active
				if q.Path == "relay" {
					relays += q.Active
				}
			}
			if stats.Sessions != len(mounts) || stats.ActiveSessions < want || stats.OpenHandles != want || stats.OpenDirCursors != want ||
				stats.Watches != want || snap.Relay.Rejected != 0 {
				t.Fatalf("after %d drops: server=%+v relay=%+v", drops, stats, snap.Relay)
			}
			if active == want && stats.ActiveConnections == int64(want) && snap.Relay.InUse == relays &&
				len(snap.Workspaces) == min(1, want) {
				if *scheduleSoak > 0 && (drops%5 == 0 || want == 0) {
					runtime.GC()
					var mem runtime.MemStats
					runtime.ReadMemStats(&mem)
					t.Logf("elapsed=%s drops=%d writes=%d connections=%d relay=%d sessions=%d handles=%d cursors=%d watches=%d heapKiB=%d goroutines=%d",
						time.Since(start).Round(time.Millisecond), drops, rounds*len(mounts), active, relays, stats.Sessions,
						stats.OpenHandles, stats.OpenDirCursors, stats.Watches, mem.HeapAlloc/1024, runtime.NumGoroutine())
				}
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("after %d drops: active=%d relay=%+v workspaces=%d server=%+v", drops, active, snap.Relay, len(snap.Workspaces), stats)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	sample(len(mounts))
	for drops < 2 || time.Now().Before(end) {
		until := time.Now().Add(2 * time.Second)
		for {
			rounds++
			runMounts(t, mounts, func(m *soakMount) error { return m.exercise(rounds) })
			if now := time.Now(); !now.Before(until) || !now.Before(end) {
				break
			}
			// Drain frequently enough for the default 256-event journal.
			if rounds%6 == 0 {
				runMounts(t, mounts, (*soakMount).poll)
			}
			time.Sleep(25 * time.Millisecond)
		}
		if err := registration.Close(); err != nil {
			t.Fatal(err)
		}
		registration = register()
		runMounts(t, mounts, func(m *soakMount) error { return m.recover(t.Context()) })
		drops++
		sample(len(mounts))
	}
	runMounts(t, mounts, (*soakMount).verify)
	if svc.PeerBytes() == 0 || svc.RelayBytes() == 0 {
		t.Fatal("expected both UDP and relay traffic")
	}
	for _, m := range mounts {
		_, err := m.client.Unsubscribe(m.watch)
		if err := errors.Join(err, m.mount.Close(m.dir), m.mount.Close(m.file), m.client.Close(), m.ep.Close()); err != nil {
			t.Fatal(err)
		}
	}
	if err := registration.Close(); err != nil {
		t.Fatal(err)
	}
	// Session records intentionally outlive the transport until lease expiry.
	sample(0)
}

func runMounts(t *testing.T, mounts []*soakMount, fn func(*soakMount) error) {
	t.Helper()
	var wg sync.WaitGroup
	for i, m := range mounts {
		wg.Go(func() {
			if err := fn(m); err != nil {
				t.Errorf("client %d: %v", i, err)
			}
		})
	}
	wg.Wait()
	if t.Failed() {
		t.FailNow()
	}
}
