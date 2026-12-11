package scheduletui

import (
	"bufio"
	"net"
	"strings"
	"testing"
	"time"

	"developer-mount/internal/schedule"
)

func TestRenderUsesLiveSchedulerSnapshot(t *testing.T) {
	const (
		credential = "relay-registration-credential"
		mountToken = "integration-test-token"
		id         = "lab-workspace"
		tcpAddr    = "203.0.113.10:17890"
	)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	svc := schedule.NewService()
	go func() { _ = svc.Serve(ln) }()

	registerConn, err := net.DialTimeout("tcp", ln.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatalf("Dial() error = %v", err)
	}
	t.Cleanup(func() { _ = registerConn.Close() })
	if err := writeLine(registerConn, `{"op":"register","workspaceId":"`+id+`","credential":"`+credential+`","tcp":["`+tcpAddr+`"]}`); err != nil {
		t.Fatalf("register write error = %v", err)
	}
	if _, err := bufio.NewReader(registerConn).ReadString('\n'); err != nil {
		t.Fatalf("register read error = %v", err)
	}

	rejected, err := net.DialTimeout("tcp", ln.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatalf("Dial() error = %v", err)
	}
	if err := writeLine(rejected, `{"op":"register","workspaceId":"`+id+`","credential":"`+mountToken+`"}`); err != nil {
		t.Fatalf("reject write error = %v", err)
	}
	if _, err := bufio.NewReader(rejected).ReadString('\n'); err != nil {
		t.Fatalf("reject read error = %v", err)
	}
	_ = rejected.Close()

	snap := svc.Snapshot()
	view := Render(Screen{
		Addr:    ln.Addr().String(),
		Started: time.Now().Add(-time.Minute),
		Now:     time.Now(),
		Snap:    snap,
		Width:   100,
		Height:  32,
	})
	plain := stripANSI(view)
	for _, want := range []string{id, tcpAddr, "在线", "注册上线", "凭据不正确", "q 退出"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q\n%s", want, plain)
		}
	}
	if strings.Contains(plain, credential) || strings.Contains(plain, mountToken) {
		t.Fatalf("console shows a credential\n%s", plain)
	}
	assertFrame(t, plain, 99, 31)
}

func writeLine(conn net.Conn, line string) error {
	_, err := conn.Write([]byte(line + "\n"))
	return err
}
