package server

import (
	"net"
	"testing"
	"time"
)

func TestCloseStopsServe(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	srv := New(ln.Addr().String())
	srv.RootPath = t.TempDir()
	srv.AuthToken = "integration-test-token"
	srv.DisableWatch = true
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()

	deadline := time.Now().Add(2 * time.Second)
	for !srv.running.Load() {
		if time.Now().After(deadline) {
			t.Fatal("server did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := srv.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve() error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve() did not return after Close()")
	}
}
