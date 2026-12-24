package integration

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"developer-mount/internal/client"
	"developer-mount/internal/clientcore"
	"developer-mount/internal/protocol"
	"developer-mount/internal/server"
)

const testReadOnlyToken = "integration-readonly-token"

func connectAuthed(t *testing.T, addr, token, instance string) *client.Client {
	t.Helper()
	cli := client.New(addr)
	if err := cli.Connect(); err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	if _, err := cli.Hello(); err != nil {
		t.Fatalf("Hello() error = %v", err)
	}
	if _, err := cli.Auth(token); err != nil {
		t.Fatalf("Auth(%s) error = %v", instance, err)
	}
	if _, err := cli.CreateSession(instance, 30); err != nil {
		t.Fatalf("CreateSession(%s) error = %v", instance, err)
	}
	return cli
}

func TestReadOnlyTokenCannotCreateReadWriteTokenCan(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "seed.txt"), []byte("seed"), 0o644); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	srv := server.New(ln.Addr().String())
	srv.AuthToken = testAuthToken
	srv.RootPath = root
	srv.AccessTokens = []server.AccessToken{{
		Token:     testReadOnlyToken,
		Principal: "reviewer",
		ReadOnly:  true,
	}}
	serveTestWorkspace(t, srv, ln)

	ro := connectAuthed(t, ln.Addr().String(), testReadOnlyToken, "ro-client")
	_, err = ro.Create(ro.RootNodeID, "from-reviewer.txt", false)
	if err == nil {
		t.Fatal("read-only Create succeeded")
	}
	var protocolErr *clientcore.ProtocolError
	if !errors.As(err, &protocolErr) || protocolErr.Code != protocol.ErrAccessDenied {
		t.Fatalf("read-only Create error = %v, want ERR_ACCESS_DENIED", err)
	}

	rw := connectAuthed(t, ln.Addr().String(), testAuthToken, "rw-client")
	created, err := rw.Create(rw.RootNodeID, "from-developer.txt", false)
	if err != nil {
		t.Fatalf("read-write Create error = %v", err)
	}
	if _, err := rw.Write(created.HandleID, 0, []byte("ok")); err != nil {
		t.Fatalf("read-write Write error = %v", err)
	}
	if _, err := rw.CloseHandle(created.HandleID); err != nil {
		t.Fatalf("read-write CloseHandle error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "from-developer.txt")); err != nil {
		t.Fatalf("read-write file missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "from-reviewer.txt")); !os.IsNotExist(err) {
		t.Fatalf("read-only create leaked file: err=%v", err)
	}

	status := srv.SnapshotStatus(time.Now())
	if len(status.Mounts) < 2 {
		t.Fatalf("status mounts = %+v, want both tokens", status.Mounts)
	}
	var sawRO, sawRW bool
	for _, rec := range status.Mounts {
		if rec.Principal == "reviewer" && rec.ReadOnly && rec.RootPath != "" {
			sawRO = true
		}
		if rec.Principal == "developer" && !rec.ReadOnly && rec.RootPath != "" {
			sawRW = true
		}
	}
	if !sawRO || !sawRW {
		t.Fatalf("who-mounted-what missing: %+v", status.Mounts)
	}
}
