package integration

import (
	"testing"
	"time"

	"developer-mount/internal/client"
	"developer-mount/internal/schedule"
)

func TestScheduledTLSQualityKeepsRelayDuringDirectCooldown(t *testing.T) {
	const id = "quality"
	bridge, tlsConfig := startTLSWorkspace(t)
	svc, scheduler := startScheduler(t)
	registration := registerWorkspace(t, scheduler, id, bridge, []string{}, nil)
	ep := openClientEndpoint(t, scheduler, id, nil, nil, svc)
	addr := ep.Addr

	direct, _ := exchangeSession(t, addr, tlsConfig, "udp")
	defer direct.Close()
	appendRouteFile(t, direct, "", "udp")
	q := ep.Quality()
	if q.Path != "peer" || q.Via != "udp" || q.Active != 1 || q.UDP == nil || q.UDP.SentPackets == 0 ||
		q.DirectFailures != 0 || q.Switches != 0 || q.UploadBytes == 0 || q.DownloadBytes == 0 || svc.RelayBytes() != 0 {
		t.Fatalf("unexpected direct transfer quality %+v", q)
	}

	// Close the remote end while the mount is connected. Re-register with
	// UDP available, so only the endpoint's cooldown keeps it on relay.
	disconnected := time.Now()
	if err := registration.Close(); err != nil {
		t.Fatal(err)
	}
	registerWorkspace(t, scheduler, id, bridge, []string{}, nil)
	if _, err := direct.Heartbeat(); err == nil {
		t.Fatal("heartbeat succeeded on the terminated UDP stream")
	}
	q = waitForIdleRoute(t, ep)
	const cooldown = 30 * time.Second
	minRemaining := cooldown - time.Since(disconnected)
	if q.DirectFailures != 1 || q.Reason != "direct_disconnected" ||
		q.RetryAfterMS < minRemaining.Milliseconds() || q.RetryAfterMS > cooldown.Milliseconds() {
		t.Fatalf("expected one direct failure and a 30s cooldown, got %+v", q)
	}

	contents := "udp"
	for _, part := range []string{"-first", "-second"} {
		if !t.Run("relay"+part, func(t *testing.T) {
			before := svc.RelayBytes()
			relay, _ := exchangeSession(t, addr, tlsConfig, "relay"+part)
			defer relay.Close()
			appendRouteFile(t, relay, contents, part)
			current := ep.Quality()
			if current.Path != "relay" || current.Via != "relay" || current.Active != 1 || current.UDP != nil || current.Reason != "direct_disconnected" ||
				current.DirectFailures != 1 || current.Switches != 1 || current.RetryAfterMS <= 0 || current.RetryAfterMS > q.RetryAfterMS {
				t.Fatalf("unexpected quality %+v", current)
			}
			if current.UploadBytes <= q.UploadBytes || current.DownloadBytes <= q.DownloadBytes || svc.RelayBytes() <= before {
				t.Fatalf("missing relay traffic, prior %+v current %+v", q, current)
			}
		}) {
			return
		}
		contents += part
		q = waitForIdleRoute(t, ep)
	}
	// A second connection during cooldown must preserve the first switch
	// and its cause without reporting another switch.
	h := q.History
	if len(h) < 4 || h[2].Kind != "switched" || h[2].From != "udp" || h[2].Via != "relay" ||
		h[2].Reason != "direct_disconnected" || h[3].Kind != "selected" || h[3].Via != "relay" {
		t.Fatalf("unexpected cooldown history: %+v", h)
	}
	sessions := svc.Snapshot().Sessions
	if len(sessions) != 3 || sessions[0].Via != "udp" || sessions[1].Via != "relay" || sessions[2].Via != "relay" {
		t.Fatalf("unexpected scheduler route history %+v", sessions)
	}
}

func waitForIdleRoute(t *testing.T, ep *schedule.Endpoint) schedule.RouteQuality {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		q := ep.Quality()
		if q.Active == 0 {
			return q
		}
		select {
		case <-deadline.C:
			t.Fatalf("endpoint did not drain, quality %+v", q)
		case <-tick.C:
		}
	}
}

// Reopen the same file on each TLS session and verify all preceding writes.
func appendRouteFile(t *testing.T, c *client.Client, previous, suffix string) {
	t.Helper()
	const name = "routes.txt"
	var handle uint64
	if previous == "" {
		file, err := c.Create(c.RootNodeID, name, false)
		if err != nil {
			t.Fatal(err)
		}
		handle = file.HandleID
	} else {
		file, err := c.Lookup(c.RootNodeID, name)
		if err != nil {
			t.Fatal(err)
		}
		opened, err := c.OpenWrite(file.Entry.NodeID, false)
		if err != nil {
			t.Fatal(err)
		}
		handle = opened.HandleID
	}
	defer c.CloseHandle(handle)
	if _, err := c.Write(handle, int64(len(previous)), []byte(suffix)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Flush(handle); err != nil {
		t.Fatal(err)
	}
	want := previous + suffix
	read, err := c.Read(handle, 0, uint32(len(want)+1))
	if err != nil || string(read.Data) != want {
		t.Fatalf("read %q, want %q, error %v", read.Data, want, err)
	}
}
