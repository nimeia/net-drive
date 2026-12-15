package schedule

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"
)

func TestDirectCooldownBackoffAndRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := &routeState{}
		ep := &Endpoint{routes: m}
		direct := &route{path: "peer", via: "tcp"}
		m.selected(direct, m.plan())
		m.failed(direct)
		m.failed(direct) // simultaneous failures must not multiply the delay
		for _, wait := range []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 2 * time.Minute} {
			if q := ep.Quality(); q.RetryAfterMS != wait.Milliseconds() {
				t.Fatalf("cooldown = %d ms, want %v", q.RetryAfterMS, wait)
			}
			time.Sleep(wait - time.Millisecond)
			old := m.plan()
			if !old.relayOnly || old.trial {
				t.Fatal("premature direct attempt")
			}
			olderRelay := &route{path: "relay", via: "relay"}
			m.selected(olderRelay, old)
			time.Sleep(time.Millisecond)
			plan := m.plan()
			if plan.relayOnly || !plan.trial {
				t.Fatal("did not try direct after cooldown")
			}
			if other := m.plan(); !other.relayOnly || other.trial {
				t.Fatal("multiple simultaneous trials")
			}
			m.selected(&route{path: "relay", via: "relay", missed: true}, plan)
			m.failed(olderRelay)
			m.failedSetup(old, 0, io.EOF)
			if ep.Quality().RetryAfterMS == 0 {
				t.Fatal("a stale relay failure cancelled a newer cooldown")
			}
		}
		time.Sleep(maxCooldown)
		m.selected(direct, m.plan())
		if q := ep.Quality(); q.Reason != "" || q.RetryAfterMS != 0 || q.Via != "tcp" || q.Switches != 2 {
			t.Fatalf("did not restore direct path: %+v", q)
		}
		m.failed(direct)
		if q := ep.Quality(); q.RetryAfterMS != directCooldown.Milliseconds() {
			t.Fatalf("stale backoff after successful trial: %+v", q)
		}
		m.failedSetup(m.plan(), 0, io.EOF)
		if next := m.plan(); next.relayOnly || !next.trial {
			t.Fatal("a failed relay setup blocked direct recovery")
		}
	})
}

func TestSustainedRetriesDivertOnlyNewDials(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		writer, reader, tx := simulatedStreams(t, time.Millisecond)
		m := &routeState{}
		ep := &Endpoint{routes: m}
		direct := &route{path: "peer", via: "udp", conn: writer}
		m.selected(direct, m.plan())
		m.start(direct)
		defer m.stop(direct)
		var samples retrySamples
		// Drop one in four first transmissions during selected writes. A
		// good batch between bursts must clear the first warning.
		payload := bytes.Repeat([]byte("s"), 64*udpPayload)
		got := make([]byte, len(payload))
		for i, lossy := range []bool{true, false, true, true, true, false} {
			dropped := make(map[uint32]bool)
			tx.deliver = func(p []byte) {
				seq := binary.BigEndian.Uint32(p[1:])
				if lossy && p[0] == 'D' && seq%4 == 0 && !dropped[seq] {
					dropped[seq] = true
					return
				}
				reader.handleDatagram(p)
			}
			if n, err := writer.Write(payload); err != nil || n != len(payload) {
				t.Fatalf("batch %d wrote %d: %v", i, n, err)
			}
			m.observe(&samples, writer)
			if _, err := io.ReadFull(reader, got); err != nil || !bytes.Equal(got, payload) {
				t.Fatalf("batch %d corrupted: %v", i, err)
			}
			q := ep.Quality()
			relay := m.plan().relayOnly
			if relay != (i >= 3) || q.Active != 1 || q.Via != "udp" || q.UDP == nil || q.DirectFailures != 0 {
				t.Fatalf("batch %d relay=%v quality=%+v", i, relay, q)
			}
			if relay && (q.Reason != "udp_retransmits" || q.RetryAfterMS <= 0) {
				t.Fatalf("missing retry warning: %+v", q)
			}
			if relay && (len(q.History) != 2 || q.History[1].Kind != "degraded" || q.History[1].Reason != "udp_retransmits") {
				t.Fatalf("expected one degradation event for the cooldown: %+v", q.History)
			}
		}
	})
}

func TestDirectTrialWhileRelayStillActive(t *testing.T) {
	svc, addr := startScheduleService(t)
	registerWorkspace(t, addr, "trial", startEcho(t), nil, nil)
	ep := dialWorkspace(t, addr, "trial", nil, nil, svc)
	connect := func(via string) net.Conn {
		c, err := net.DialTimeout("tcp", ep.Addr, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := c.Write([]byte(via)); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(via))
		if _, err := io.ReadFull(c, got); err != nil || string(got) != via || ep.Quality().Via != via {
			t.Fatalf("unexpected echo %q on %+v, error %v", got, ep.Quality(), err)
		}
		return c
	}
	first := connect("tcp")
	ep.routes.failed(&route{path: "peer"})
	relay := connect("relay")
	ep.routes.mu.Lock()
	ep.routes.policy.until = time.Now().Add(-time.Second)
	ep.routes.mu.Unlock()
	trial := connect("tcp")
	if q := ep.Quality(); q.Active != 3 || q.Switches != 2 || q.RetryAfterMS != 0 {
		t.Fatalf("unexpected concurrent route state: %+v", q)
	}
	_ = trial.Close()
	deadline := time.Now().Add(2 * time.Second)
	for ep.Quality().Active == 3 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if q := ep.Quality(); q.Active != 2 || q.Via != "relay" || q.DirectFailures != 1 || q.RetryAfterMS != 0 {
		t.Fatalf("local close changed policy or hid the active relay: %+v", q)
	}
	for _, c := range []net.Conn{relay, first} {
		if _, err := c.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
		var got [1]byte
		if _, err := io.ReadFull(c, got[:]); err != nil || got[0] != 'x' {
			t.Fatalf("existing route stopped working: %q, %v", got, err)
		}
	}
	if err := ep.Close(); err != nil {
		t.Fatal(err)
	}
	if q := ep.Quality(); q.Active != 0 || q.UploadBytes != 13 || q.DownloadBytes != 13 || q.DirectFailures != 1 {
		t.Fatalf("incorrect lifetime counters: %+v", q)
	}
}
