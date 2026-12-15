package schedule

import (
	"bytes"
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func limitedService(t *testing.T, limits RelayLimits) (*Service, net.Listener) {
	t.Helper()
	svc, err := NewServiceWithRelayLimits(limits)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- svc.Serve(ln) }()
	t.Cleanup(func() {
		_ = ln.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return svc, ln
}

func waitForSlots(t *testing.T, svc *Service, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		stats := svc.Snapshot().Relay
		if stats.InUse == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("want %d reserved relays, got %+v", want, stats)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestRelayCapacityAndDirectIsolation(t *testing.T) {
	for _, bad := range []RelayLimits{{MaxSessions: -1}, {MaxPerWorkspace: -1}, {BytesPerSecond: -1}} {
		if _, err := NewServiceWithRelayLimits(bad); err == nil {
			t.Fatalf("accepted invalid limits %+v", bad)
		}
	}
	limits := RelayLimits{MaxSessions: 2, MaxPerWorkspace: 1}
	svc, ln := limitedService(t, limits)
	addr := ln.Addr().String()
	echo := startEcho(t)
	for _, id := range []string{"a", "b", "c"} {
		registerWorkspace(t, addr, id, echo, []string{}, []string{})
	}
	denied := func(id string) {
		t.Helper()
		ep, err := OpenLocalEndpoint(t.Context(), JoinConfig{SchedAddr: addr, WorkspaceID: id})
		if ep != nil {
			_ = ep.Close()
			t.Fatal("unexpected extra relay")
		}
		if err == nil || err.Error() != "relay capacity reached" {
			t.Fatalf("unexpected error %v", err)
		}
	}
	a := dialWorkspace(t, addr, "a", nil, nil, svc)
	denied("a")
	b := dialWorkspace(t, addr, "b", nil, nil, svc)
	denied("c")
	if stats := svc.Snapshot().Relay; stats.Limits != limits || stats.InUse != 2 || stats.Rejected != 2 {
		t.Fatalf("unexpected relay state %+v", stats)
	}
	registerWorkspace(t, addr, "direct", echo, nil, nil)
	direct := dialWorkspace(t, addr, "direct", nil, nil, svc)
	exchangePayload(t, direct.Addr, "still-direct")
	_ = direct.Close()
	if direct.Path != "peer" || svc.RelayBytes() != 0 || svc.PeerBytes() != 2*int64(len("still-direct")) {
		t.Fatal("limits affected direct transfer")
	}
	_ = a.Close()
	waitForSlots(t, svc, 1)
	again := dialWorkspace(t, addr, "a", nil, nil, svc)
	exchangePayload(t, again.Addr, "again")
	exchangePayload(t, b.Addr, "still-active")
	waitForSlots(t, svc, 0)
	svc.relays.mu.Lock()
	defer svc.relays.mu.Unlock()
	if len(svc.relays.byWorkspace) != 0 {
		t.Fatal("retained empty workspace quotas")
	}
}

func TestRelayCapacityConcurrentReservations(t *testing.T) {
	const clients, slots = 12, 3
	svc, ln := limitedService(t, RelayLimits{MaxSessions: slots})
	addr := ln.Addr().String()
	registerWorkspace(t, addr, "parallel", startEcho(t), []string{}, []string{})
	var wg sync.WaitGroup
	accepted := make(chan *Endpoint, clients)
	for range clients {
		wg.Go(func() {
			ep, err := OpenLocalEndpoint(t.Context(), JoinConfig{SchedAddr: addr, WorkspaceID: "parallel"})
			if err == nil {
				accepted <- ep
			} else if err.Error() != "relay capacity reached" {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	close(accepted)
	if stats := svc.Snapshot().Relay; len(accepted) != slots || stats.InUse != slots || stats.Rejected != clients-slots {
		t.Errorf("%d accepted, pool %+v", len(accepted), stats)
	}
	for ep := range accepted {
		_ = ep.Close()
	}
	waitForSlots(t, svc, 0)
}

func TestRelayCapacityReleasedAfterFailedBridge(t *testing.T) {
	svc, ln := limitedService(t, RelayLimits{MaxSessions: 1})
	addr := ln.Addr().String()
	// Port zero cannot be the target of a TCP connection.
	registerWorkspace(t, addr, "off", "127.0.0.1:0", []string{}, []string{})
	ep, err := OpenLocalEndpoint(t.Context(), JoinConfig{SchedAddr: addr, WorkspaceID: "off"})
	if err == nil || ep != nil || svc.Snapshot().Relay.InUse != 0 {
		t.Fatalf("failed setup retained a slot, err=%v", err)
	}
	registerWorkspace(t, addr, "working", startEcho(t), []string{}, []string{})
	live := dialWorkspace(t, addr, "working", nil, nil, svc)
	exchangePayload(t, live.Addr, "ok")
	waitForSlots(t, svc, 0)
}

func TestRelaySharedBandwidth(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const rate = 10000
		svc, err := NewServiceWithRelayLimits(RelayLimits{BytesPerSecond: rate})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var receivers [4]atomic.Int64
		var transfers, relays sync.WaitGroup
		start := time.Now()
		for i := range 2 {
			a, left := net.Pipe()
			b, right := net.Pipe()
			defer a.Close()
			defer b.Close()
			relays.Go(func() {
				svc.spliceRelay(ctx, prefixConn{Conn: left}, prefixConn{Conn: right})
			})
			for j, src := range []net.Conn{a, b} {
				dst := []net.Conn{b, a}[j]
				index := 2*i + j
				want := bytes.Repeat([]byte{byte(index + 1)}, rate/4)
				transfers.Go(func() {
					if _, err := src.Write(want); err != nil {
						t.Error(err)
					}
				})
				transfers.Go(func() {
					got := make([]byte, len(want))
					for n := 0; n < len(got); {
						read, err := dst.Read(got[n:])
						if err != nil {
							t.Error(err)
							return
						}
						n += read
						receivers[index].Add(int64(read))
					}
					if !bytes.Equal(got, want) {
						t.Error("corrupt relay data")
					}
				})
			}
		}
		time.Sleep(400 * time.Millisecond)
		synctest.Wait()
		for i := range receivers {
			if n := receivers[i].Load(); n < 700 || n > 1400 {
				t.Fatalf("flow %d received %d bytes in 400 ms", i, n)
			}
		}
		transfers.Wait()
		synctest.Wait()
		if got := svc.RelayBytes(); got != rate || time.Since(start) != 980*time.Millisecond {
			t.Fatalf("forwarded %d bytes over both directions in %v", got, time.Since(start))
		}
		cancel()
		relays.Wait()
	})
}

func TestRelayBandwidthCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limit := newRelayBandwidth(1)
		start := time.Now()
		if err := limit.wait(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 2)
		for range 2 {
			go func() { done <- limit.wait(ctx, 1) }()
		}
		synctest.Wait()
		cancel()
		for range 2 {
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatalf("pending turn: %v", err)
			}
		}
		if !time.Now().Equal(start) {
			t.Fatal("cancellation waited for a timer")
		}
		if err := limit.wait(t.Context(), 1); err != nil || time.Since(start) != time.Second {
			t.Fatalf("cancelled writers left debt: %v, %v", err, time.Since(start))
		}
	})
}

func TestLimitedRelayShutsDownDuringTransfer(t *testing.T) {
	svc, ln := limitedService(t, RelayLimits{BytesPerSecond: 1, MaxSessions: 1})
	addr := ln.Addr().String()
	registerWorkspace(t, addr, "slow", startEcho(t), []string{}, []string{})
	ep := dialWorkspace(t, addr, "slow", nil, nil, svc)
	c, err := net.DialTimeout("tcp", ep.Addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Write(make([]byte, 4096)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for svc.RelayBytes() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := svc.RelayBytes(); got != 1 {
		t.Fatalf("expected a single byte of initial credit, forwarded %d", got)
	}
	_ = ln.Close()
	waitForSlots(t, svc, 0)
}
