package server

import (
	"net"
	"testing"
	"time"

	"developer-mount/internal/clientcore"
)

func TestControlAndFaultCountersFollowTheRequestPath(t *testing.T) {
	root := t.TempDir()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	srv := New(ln.Addr().String())
	srv.RootPath = root
	srv.AuthToken = "devmount-dev-token"
	go func() { _ = srv.Serve(ln) }()

	cli := clientcore.New(ln.Addr().String())
	if err := cli.Connect(); err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	if _, err := cli.Hello(); err != nil {
		t.Fatalf("Hello() error = %v", err)
	}
	if authResp, err := cli.Auth(srv.AuthToken); err != nil || !authResp.Authenticated {
		t.Fatalf("Auth() error=%v authenticated=%v", err, authResp.Authenticated)
	}
	if sessionResp, err := cli.CreateSession("runtime-path", 30); err != nil || sessionResp.SessionID == 0 {
		t.Fatalf("CreateSession() error=%v session=%+v", err, sessionResp)
	}
	if _, err := cli.Heartbeat(); err != nil {
		t.Fatalf("Heartbeat() error = %v", err)
	}

	snap := srv.SnapshotRuntime(time.Now())
	if snap.Control.Hello.Count == 0 || snap.Control.Auth.Count == 0 || snap.Control.CreateSession.Count == 0 || snap.Control.Heartbeat.Count == 0 {
		t.Fatalf("control snapshot = %+v, want hello/auth/create_session/heartbeat counts > 0", snap.Control)
	}

	before := snap.Faults
	faultConn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("Dial(fault) error = %v", err)
	}
	if _, err := faultConn.Write([]byte{0, 0, 1, 0, 0}); err != nil {
		t.Fatalf("Write(partial frame) error = %v", err)
	}
	if err := faultConn.Close(); err != nil {
		t.Fatalf("Close(fault) error = %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	var faults FaultLogRuntimeSnapshot
	for {
		faults = srv.SnapshotRuntime(time.Now()).Faults
		if faults.SuppressedUnexpectedEOF > before.SuppressedUnexpectedEOF {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("fault snapshot = %+v, want suppressed_unexpected_eof > %d", faults, before.SuppressedUnexpectedEOF)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if faults.Logged != before.Logged {
		t.Fatalf("logged faults = %d, want %d after a classified unexpected EOF", faults.Logged, before.Logged)
	}

	loggedConn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("Dial(logged) error = %v", err)
	}
	if _, err := loggedConn.Write([]byte{0, 0, 0, 1}); err != nil {
		t.Fatalf("Write(invalid frame) error = %v", err)
	}
	if err := loggedConn.Close(); err != nil {
		t.Fatalf("Close(logged) error = %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for {
		faults = srv.SnapshotRuntime(time.Now()).Faults
		if faults.Logged > before.Logged {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("fault snapshot = %+v, want logged > %d", faults, before.Logged)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
