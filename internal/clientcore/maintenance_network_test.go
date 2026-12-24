package clientcore

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"developer-mount/internal/protocol"
	"developer-mount/internal/transport"
)

func TestRecoveryCancellationInterruptsTLSHandshake(t *testing.T) {
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	c := New(ln.Addr().String())
	c.TLSConfig = &tls.Config{ServerName: "localhost"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := c.reconnectAndRecover(ctx, "token", time.Second)
		done <- err
	}()
	_ = ln.SetDeadline(time.Now().Add(3 * time.Second))
	peer, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	// Wait for the first TLS flight, then withhold the server handshake.
	_ = peer.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := peer.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("reconnectAndRecover error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("TLS handshake did not stop on cancellation")
	}
}

func TestRecoveryCancellationInterruptsStalledHello(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := New("offline")
		local, remote := net.Pipe()
		defer remote.Close()
		c.Dial = func(_, _ string) (net.Conn, error) { return local, nil }
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		start := time.Now()
		if _, err := c.reconnectAndRecover(ctx, "token", time.Second); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("reconnectAndRecover error = %v, want context.DeadlineExceeded", err)
		}
		if elapsed := time.Since(start); elapsed != 100*time.Millisecond {
			t.Fatalf("canceled recovery took %v", elapsed)
		}
		if _, err := remote.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
			t.Fatalf("private connection still open after cancellation: %v", err)
		}
	})
}

func TestRecoveryCanceledDuringCustomDialDoesNotSendHello(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := New("offline")
	local, remote := net.Pipe()
	defer remote.Close()
	conn := &interruptedWriteConn{Conn: local}
	c.Dial = func(_, _ string) (net.Conn, error) {
		cancel()
		return conn, nil
	}
	if _, err := c.reconnectAndRecover(ctx, "token", time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("reconnectAndRecover error = %v, want context.Canceled", err)
	}
	if conn.writes != 0 || c.Conn != nil {
		t.Fatalf("used socket returned after cancellation: writes=%d connected=%t", conn.writes, c.Conn != nil)
	}
}

func TestRecoveryBacksOffDuringOutage(t *testing.T) {
	for _, tt := range []struct {
		name         string
		lease        uint32
		delay, limit time.Duration
	}{
		{"default", 30, time.Second, 5 * time.Second},
		{"short lease", 6, time.Second, 2 * time.Second},
		{"long custom delay", 30, 8 * time.Second, 8 * time.Second},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := New("offline")
				c.state.LeaseSeconds = tt.lease
				var attempts []time.Time
				c.Dial = func(_, _ string) (net.Conn, error) {
					attempts = append(attempts, time.Now())
					return nil, &net.DNSError{Err: "network changed", IsTemporary: true}
				}
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				start := time.Now()
				if _, err := c.reconnectAndRecover(ctx, "token", tt.delay); !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("reconnectAndRecover error = %v, want context.DeadlineExceeded", err)
				}
				if elapsed := time.Since(start); elapsed != time.Minute {
					t.Fatalf("canceled retry waited %v", elapsed)
				}
				t.Logf("attempts during one minute offline: %d", len(attempts))
				if len(attempts) < 3 || attempts[0] != start || attempts[1].Sub(start) != tt.delay {
					t.Fatalf("expected an immediate attempt and a first retry after %v: %v", tt.delay, attempts)
				}
				limit := tt.delay
				for i := 2; i < len(attempts); i++ {
					limit = min(tt.limit, 2*limit)
					if wait := attempts[i].Sub(attempts[i-1]); wait < max(tt.delay, limit*3/4) || wait > limit {
						t.Fatalf("unexpected wait for retry %d: %v", i, wait)
					}
				}
			})
		})
	}
}

func answerRecoveryRequest(t *testing.T, peer net.Conn, op protocol.Opcode, resp any) {
	t.Helper()
	h, _, err := transport.DecodeFrame(peer)
	if err != nil || h.Opcode != op {
		t.Fatalf("got opcode %v, want %v, err=%v", h.Opcode, op, err)
	}
	h.Flags = 0
	h.Opcode++
	if _, isError := resp.(protocol.ErrorResp); isError {
		h.Flags = protocol.FlagError
		h.Opcode = protocol.OpcodeErrorResp
	}
	writePipeResponse(t, peer, h, resp)
}

func TestRecoveryRetriesClosedPipeAndStopsOnAuthDenial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := New("changing network")
		c.SessionID = 42
		c.updateHandle(TrackedHandle{HandleID: 12, NodeID: 8, Writable: true})
		second, peer := net.Pipe()
		defer peer.Close()
		defer second.Close()
		var attempts int
		c.Dial = func(_, _ string) (net.Conn, error) {
			attempts++
			if attempts == 1 {
				local, closed := net.Pipe()
				_ = closed.Close()
				return local, nil
			}
			return second, nil
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := c.reconnectAndRecover(ctx, "token", time.Second)
			done <- err
		}()
		_ = peer.SetDeadline(time.Now().Add(5 * time.Second))
		answerRecoveryRequest(t, peer, protocol.OpcodeHelloReq, protocol.HelloResp{})
		answerRecoveryRequest(t, peer, protocol.OpcodeAuthReq, protocol.ErrorResp{Code: protocol.ErrAuthRequired})
		err := <-done
		if !hasProtocolCode(err, protocol.ErrAuthRequired) || attempts != 2 {
			t.Fatalf("expected one retry before authentication failure, attempts=%d err=%v", attempts, err)
		}
		if c.Conn != nil || c.SessionID != 42 || len(c.SnapshotRecoveryState().Handles) != 1 {
			t.Fatal("failed recovery published partial state")
		}
	})
}

func TestWatchRetryableAckFailureWaitsForPollInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := New("watch")
		local, peer := net.Pipe()
		defer peer.Close()
		defer local.Close()
		c.Conn = local
		c.updateWatch(TrackedWatch{WatchID: 2, NodeID: c.RootNodeID})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		opts := WatchOptions{
			PollEvery: time.Second, InvalidateOnOverflow: true,
			OnResync: func(protocol.ResyncResp) error { return nil },
		}
		go func() { done <- c.MaintainWatch(ctx, opts) }()
		start := time.Now()
		for i, reply := range []protocol.PollEventsResp{
			{Events: []protocol.WatchEvent{{EventSeq: 1}}},
			{NeedsResync: true, LatestSeq: 2},
			{},
		} {
			answerRecoveryRequest(t, peer, protocol.OpcodePollEventsReq, reply)
			if elapsed := time.Since(start); elapsed != time.Duration(i)*opts.PollEvery {
				t.Fatalf("poll %d arrived after %v", i, elapsed)
			}
			if i < 2 {
				answerRecoveryRequest(t, peer, protocol.OpcodeAckEventsReq, protocol.ErrorResp{Code: protocol.ErrInternal, Retryable: true})
			}
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}
