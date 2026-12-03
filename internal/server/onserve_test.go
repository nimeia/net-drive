package server

import (
	"net"
	"testing"
	"time"
)

func TestOnServeRunsWithTheBoundAddress(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	defer ln.Close()

	srv := New(ln.Addr().String())
	srv.RootPath = t.TempDir()
	srv.AuthToken = "integration-test-token"
	srv.DisableWatch = true
	called := make(chan string, 1)
	srv.OnServe = func(addr string) {
		called <- addr
	}
	go func() { _ = srv.Serve(ln) }()

	select {
	case addr := <-called:
		if addr != ln.Addr().String() {
			t.Fatalf("OnServe addr = %q, want %q", addr, ln.Addr().String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OnServe was not called")
	}
}
