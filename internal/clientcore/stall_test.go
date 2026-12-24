package clientcore

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

func TestWaitForConnTimesOutDuringStall(t *testing.T) {
	c := New("127.0.0.1:1")
	c.StallTimeout = 40 * time.Millisecond
	c.BeginStall()
	started := time.Now()
	err := c.waitForConn(time.Now().Add(time.Second))
	if !errors.Is(err, ErrStallTimeout) {
		t.Fatalf("waitForConn error = %v, want ErrStallTimeout", err)
	}
	if time.Since(started) < 30*time.Millisecond {
		t.Fatalf("stall returned too quickly")
	}
}

func TestWaitForConnReturnsAfterEndStall(t *testing.T) {
	c := New("127.0.0.1:1")
	c.StallTimeout = time.Second
	c.BeginStall()
	go func() {
		time.Sleep(20 * time.Millisecond)
		c.EndStall()
	}()
	if err := c.waitForConn(time.Now().Add(time.Second)); err != nil {
		t.Fatalf("waitForConn after EndStall error = %v", err)
	}
}

func TestMaintainSessionStallTimeoutUnmounts(t *testing.T) {
	c := New("127.0.0.1:1")
	c.Dial = func(_, _ string) (net.Conn, error) {
		return nil, errors.New("connection refused")
	}
	select {
	case c.disconnected <- struct{}{}:
	default:
	}
	var stalled time.Duration
	err := c.MaintainSession(context.Background(), MaintenanceOptions{
		AuthToken:    "token",
		StallTimeout: 50 * time.Millisecond,
		RetryDelay:   10 * time.Millisecond,
		OnStall: func(d time.Duration) {
			stalled = d
		},
	})
	if !errors.Is(err, ErrStallTimeout) {
		t.Fatalf("MaintainSession error = %v, want ErrStallTimeout", err)
	}
	if stalled <= 0 {
		t.Fatalf("OnStall duration = %v, want > 0", stalled)
	}
}

func TestMaintainSessionParentCancelIsNotStallTimeout(t *testing.T) {
	c := New("127.0.0.1:1")
	c.Dial = func(_, _ string) (net.Conn, error) {
		return nil, errors.New("connection refused")
	}
	select {
	case c.disconnected <- struct{}{}:
	default:
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	var stalled time.Duration
	err := c.MaintainSession(ctx, MaintenanceOptions{
		AuthToken:    "token",
		StallTimeout: time.Second,
		RetryDelay:   10 * time.Millisecond,
		OnStall: func(d time.Duration) {
			stalled = d
		},
	})
	if err != nil {
		t.Fatalf("MaintainSession parent timeout error = %v, want nil", err)
	}
	if stalled != 0 {
		t.Fatalf("OnStall fired during parent cancel: %v", stalled)
	}
}
