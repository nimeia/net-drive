package integration

import (
	"bytes"
	"errors"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"developer-mount/internal/client"
	"developer-mount/internal/clientcore"
	"developer-mount/internal/protocol"
	"developer-mount/internal/server"
)

type lockedLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestReadOnlyServerFlushDoesNotDenyAndWritableFlushIsDurable(t *testing.T) {
	const payload = "server-read-flush-payload"
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "hello.txt"), []byte(payload), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	srv := server.New(ln.Addr().String())
	srv.AuthToken = testAuthToken
	srv.RootPath = root

	logs := &lockedLog{}
	prev := log.Writer()
	log.SetOutput(logs)
	t.Cleanup(func() {
		_ = ln.Close()
		log.SetOutput(prev)
	})
	go func() { _ = srv.Serve(ln) }()

	cli := client.New(ln.Addr().String())
	if err := cli.Connect(); err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	if _, err := cli.Hello(); err != nil {
		t.Fatalf("Hello() error = %v", err)
	}
	if authResp, err := cli.Auth(testAuthToken); err != nil || !authResp.Authenticated {
		t.Fatalf("Auth() error=%v authenticated=%v", err, authResp.Authenticated)
	}
	if sessionResp, err := cli.CreateSession("read-flush", 30); err != nil || sessionResp.SessionID == 0 {
		t.Fatalf("CreateSession() error=%v session=%+v", err, sessionResp)
	}

	lookup, err := cli.Lookup(cli.RootNodeID, "hello.txt")
	if err != nil {
		t.Fatalf("Lookup() error = %v", err)
	}
	openResp, err := cli.OpenRead(lookup.Entry.NodeID)
	if err != nil {
		t.Fatalf("OpenRead() error = %v", err)
	}
	readResp, err := cli.Read(openResp.HandleID, 0, 64)
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	if string(readResp.Data) != payload {
		t.Fatalf("read data = %q, want %q", readResp.Data, payload)
	}
	if _, err := cli.Flush(openResp.HandleID); err != nil {
		var protocolErr *clientcore.ProtocolError
		if errors.As(err, &protocolErr) && (protocolErr.Code == protocol.ErrInternal || protocolErr.Code == protocol.ErrAccessDenied) {
			t.Fatalf("Flush(read-only) error = %v, want success without %s or %s; server log: %s", err, protocol.ErrInternal, protocol.ErrAccessDenied, logs.String())
		}
		t.Fatalf("Flush(read-only) error = %v; server log: %s", err, logs.String())
	}
	if strings.Contains(logs.String(), "Access is denied") {
		t.Fatalf("server log contains access denied after read flush: %s", logs.String())
	}
	again, err := cli.Read(openResp.HandleID, 0, 64)
	if err != nil {
		t.Fatalf("Read(after flush) error = %v", err)
	}
	if string(again.Data) != payload {
		t.Fatalf("bytes after flush = %q, want %q", again.Data, payload)
	}
	if _, err := cli.CloseHandle(openResp.HandleID); err != nil {
		t.Fatalf("CloseHandle() error = %v", err)
	}

	const written = "server-durable-bytes"
	created, err := cli.Create(cli.RootNodeID, "saved.txt", false)
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if _, err := cli.Write(created.HandleID, 0, []byte(written)); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if _, err := cli.Flush(created.HandleID); err != nil {
		t.Fatalf("Flush(writable) error = %v", err)
	}
	disk, err := os.ReadFile(filepath.Join(root, "saved.txt"))
	if err != nil {
		t.Fatalf("ReadFile(saved.txt) error = %v", err)
	}
	if string(disk) != written {
		t.Fatalf("durable bytes = %q, want %q", disk, written)
	}
	if _, err := cli.CloseHandle(created.HandleID); err != nil {
		t.Fatalf("CloseHandle(writable) error = %v", err)
	}
	t.Logf("read-only flush kept %q with no access-denied log; writable flush stored %q", payload, written)
}
