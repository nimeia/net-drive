package servertui

import (
	"net"
	"strings"
	"testing"
	"time"

	"developer-mount/internal/client"
	"developer-mount/internal/server"
)

func TestRenderUsesLiveServerSession(t *testing.T) {
	const (
		token    = "integration-test-token"
		instance = "developer-mount-ui"
	)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	root := t.TempDir()
	srv := server.New(ln.Addr().String())
	srv.RootPath = root
	srv.AuthToken = token
	srv.DisableWatch = true
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	deadline := time.Now().Add(2 * time.Second)
	for !srv.SnapshotStatus(time.Now()).Runtime.Running {
		if time.Now().After(deadline) {
			t.Fatal("server did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}

	cli := client.New(ln.Addr().String())
	if err := cli.Connect(); err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	if _, err := cli.Hello(); err != nil {
		t.Fatalf("Hello() error = %v", err)
	}
	auth, err := cli.Auth(token)
	if err != nil || !auth.Authenticated {
		t.Fatalf("Auth() response=%+v error=%v", auth, err)
	}
	created, err := cli.CreateSession(instance, 30)
	if err != nil || created.SessionID == 0 {
		t.Fatalf("CreateSession() response=%+v error=%v", created, err)
	}

	now := time.Now()
	health, _ := srv.SnapshotHealth()
	plain := stripANSI(Render(Screen{
		Width:  100,
		Height: 32,
		Now:    now,
		Data: Data{
			Status:   srv.SnapshotStatus(now),
			Health:   health,
			Runtime:  srv.SnapshotRuntime(now),
			Sessions: srv.SessionManager.List(now),
			TLS:      false,
		},
	}))
	rootShown := root
	if len(rootShown) > 24 {
		rootShown = rootShown[:24]
	}
	for _, want := range []string{instance, "活跃", "请求 3", "就绪", "监视 已关闭", rootShown} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q\n%s", want, plain)
		}
	}
	if strings.Contains(plain, token) {
		t.Fatalf("token is visible\n%s", plain)
	}
	sessions := srv.SessionManager.List(now)
	if len(sessions) != 1 || sessions[0].ClientInstanceID != instance || sessions[0].State != "active" {
		t.Fatalf("sessions = %+v", sessions)
	}
}
