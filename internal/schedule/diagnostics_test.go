package schedule

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"
)

func TestRouteRatesIndependentOfSampling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := &routeState{}
		ep := &Endpoint{routes: m}
		a := &route{path: "peer", via: "tcp"}
		b := &route{path: "relay", via: "relay"}
		check := func(up, down int64) {
			t.Helper()
			for range 3 {
				if q := ep.Quality(); q.UploadBytesPerSec != up || q.DownloadBytesPerSec != down {
					t.Fatalf("expected %d/%d bytes/s, got %+v", up, down, q)
				}
			}
		}
		m.start(a)
		check(0, 0)
		m.transferred(400, 0)
		m.transferred(0, 800)
		time.Sleep(500 * time.Millisecond)
		m.start(b)
		m.transferred(200, 40)
		check(150, 210)
		m.stop(b)
		check(150, 210)
		time.Sleep(3500 * time.Millisecond)
		check(50, 10) // only the oldest bucket expired
		m.transferred(0, 160)
		check(50, 50)
		time.Sleep(rateWindow)
		check(0, 0)
		m.transferred(40, 80)
		check(10, 20)
		m.stop(a)
		check(0, 0)
		m.start(b)
		check(0, 0)
		if q := ep.Quality(); q.UploadBytes != 640 || q.DownloadBytes != 1080 {
			t.Fatalf("lost lifetime counters: %+v", q)
		}
	})
}

func TestRouteHistoryIsBoundedAndIndependent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := &routeState{}
		ep := &Endpoint{routes: m}
		direct := &route{path: "peer", via: "udp", ticket: "private-ticket", setup: 12 * time.Millisecond}
		relay := &route{path: "relay", via: "relay"}
		m.selected(direct, m.plan())
		m.failed(direct)
		m.selected(relay, m.plan())
		m.failed(relay)
		m.failedSetup(m.plan(), time.Second, fmt.Errorf("private-address: %w", errors.New("workspace offline")))
		m.selected(direct, m.plan())
		m.failedSetup(m.plan(), time.Second, context.Canceled)
		h := ep.Quality().History
		if len(h) != 6 || h[0].Kind != "selected" || h[0].SetupMS != 12 ||
			h[1].Kind != "disconnected" || h[1].Reason != "direct_disconnected" ||
			h[2].Kind != "switched" || h[2].From != "udp" || h[2].Via != "relay" || h[2].Reason != "direct_disconnected" ||
			h[3].Kind != "disconnected" || h[3].Reason != "relay_disconnected" ||
			h[4].Kind != "failed" || h[4].Reason != "workspace_offline" || h[4].SetupMS != 1000 ||
			h[5].Kind != "switched" || h[5].From != "relay" || h[5].Via != "udp" || h[5].Reason != "" {
			t.Fatalf("unexpected route history: %+v", h)
		}
		h[0].Via = "private-copy"
		for i := range routeHistoryLimit + 2 {
			time.Sleep(time.Millisecond)
			m.failedSetup(m.plan(), time.Duration(i)*time.Millisecond, errors.New("private-error"))
		}
		q := ep.Quality()
		if len(q.History) != routeHistoryLimit || q.Switches != 2 || q.Via != "udp" || h[0].Via != "private-copy" {
			t.Fatalf("unexpected history after repeated failures: %+v", q)
		}
		for i, event := range q.History {
			if event.SetupMS != int64(i+2) || event.Reason != "setup_failed" ||
				(i > 0 && !event.At.After(q.History[i-1].At)) {
				t.Fatalf("event %d: %+v", i, event)
			}
		}
	})
}

func TestEndpointFailureReason(t *testing.T) {
	if FailureReason(nil) != "" {
		t.Fatal("success reported as failure")
	}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{errors.New("workspace offline"), "workspace_offline"},
		{errors.New("relay capacity reached"), "relay_capacity"},
		{errors.New("workspace bridge unavailable"), "workspace_unavailable"},
		{errors.New("workspace readiness timeout"), "setup_timeout"},
		{context.DeadlineExceeded, "setup_timeout"},
		{context.Canceled, "canceled"},
		{&net.DNSError{Name: "private-host", IsTimeout: true}, "setup_timeout"},
		{&net.DNSError{Name: "private-host", IsNotFound: true}, "scheduler_unreachable"},
		{&net.OpError{Op: "dial", Err: errors.New("private-error")}, "scheduler_unreachable"},
		{&net.OpError{Op: "listen", Err: errors.New("private-error")}, "setup_failed"},
		{io.EOF, "scheduler_unreachable"},
		{errors.New("workspace offline: private-error"), "setup_failed"},
	} {
		if got := FailureReason(fmt.Errorf("wrapper: %w", tc.err)); got != tc.want {
			t.Errorf("FailureReason(%v) = %s, want %s", tc.err, got, tc.want)
		}
	}
}

func TestRouteDiagnosticsDuringRelayCapacityFailure(t *testing.T) {
	svc, ln := limitedService(t, RelayLimits{MaxSessions: 1})
	addr, id := ln.Addr().String(), "private-workspace"
	registerWorkspace(t, addr, id, startEcho(t), []string{}, []string{})
	ep := dialWorkspace(t, addr, id, nil, nil, svc)
	connect := func() net.Conn {
		c, err := net.DialTimeout("tcp", ep.Addr, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	active := connect()
	payload := []byte("private-payload")
	exchange := func() {
		if _, err := active.Write(payload); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(payload))
		if _, err := io.ReadFull(active, got); err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("relay echo %q: %v", got, err)
		}
	}
	exchange()
	// A new dial is denied while the first relay continues forwarding.
	if _, err := connect().Read(make([]byte, 1)); err == nil {
		t.Fatal("unexpected second relay")
	}
	exchange()
	q := ep.Quality()
	if q.Active != 1 || q.Via != "relay" || q.Switches != 0 || q.UploadBytesPerSec == 0 || q.DownloadBytesPerSec == 0 ||
		len(q.History) != 2 || q.History[1].Kind != "failed" || q.History[1].Reason != "relay_capacity" {
		t.Fatalf("unexpected quality %+v", q)
	}
	data, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"private-", addr, ep.Addr, ep.Ticket, "relay capacity reached"} {
		if bytes.Contains(data, []byte(private)) {
			t.Fatal("diagnostics exposed connection details")
		}
	}
}
