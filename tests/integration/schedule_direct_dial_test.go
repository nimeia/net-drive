package integration

import (
	"net"
	"testing"

	"developer-mount/internal/client"
	"developer-mount/internal/server"
)

func serveTestWorkspace(t *testing.T, srv *server.Server, ln net.Listener) {
	t.Helper()
	// Serve owns a workspace directory handle. Wait for its workers before
	// testing removes the workspace, including when the listener uses TLS.
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
}

func TestDirectDialWithoutScheduler(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}

	srv := server.New(ln.Addr().String())
	srv.RootPath = t.TempDir()
	srv.AuthToken = testAuthToken
	srv.DisableWatch = true
	serveTestWorkspace(t, srv, ln)

	cli := client.New(ln.Addr().String())
	if err := cli.Connect(); err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })

	hello, err := cli.Hello()
	if err != nil {
		t.Fatalf("Hello() error = %v", err)
	}
	if hello.ServerName != "devmount-server" {
		t.Fatalf("ServerName = %q, want devmount-server", hello.ServerName)
	}
	auth, err := cli.Auth(testAuthToken)
	if err != nil || !auth.Authenticated {
		t.Fatalf("Auth() authenticated=%v error=%v", auth.Authenticated, err)
	}
}
