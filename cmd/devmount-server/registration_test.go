package main

import (
	"context"
	"net"
	"testing"
	"time"

	"developer-mount/internal/schedule"
)

func TestRegistrationFollowsSchedulerRestart(t *testing.T) {
	start := func(addr string) (net.Listener, <-chan struct{}) {
		t.Helper()
		ln, err := net.Listen("tcp4", addr)
		if err != nil {
			t.Fatal(err)
		}
		online := make(chan struct{}, 1)
		s := schedule.NewService()
		s.OnRegister(func(id, state string) {
			if id == "restart" && state == "online" {
				select {
				case online <- struct{}{}:
				default:
				}
			}
		})
		done := make(chan error, 1)
		go func() { done <- s.Serve(ln) }()
		t.Cleanup(func() {
			_ = ln.Close()
			if err := <-done; err != nil {
				t.Error(err)
			}
		})
		return ln, online
	}
	wait := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(6 * time.Second):
			t.Fatal("registration did not follow scheduler lifecycle")
		}
	}
	ln, first := start("127.0.0.1:0")
	addr := ln.Addr().String()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		maintainRegistration(ctx, schedule.JoinConfig{SchedAddr: addr, WorkspaceID: "restart", Credential: "test", BridgeAddr: "127.0.0.1:1"})
	}()
	wait(first)
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	_, second := start(addr)
	wait(second)
	cancel()
	wait(done)
}
