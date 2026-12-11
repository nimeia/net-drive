package servertui

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"developer-mount/internal/server"
)

func TestRenderOverviewHidesToken(t *testing.T) {
	const token = "integration-test-token"
	expires := time.Date(2026, 12, 4, 18, 42, 1, 0, time.Local)
	screen := Screen{
		Width:  100,
		Height: 32,
		Now:    expires,
		Data: Data{
			Status: server.ServerStatus{
				Name:             "devmount-server",
				Version:          "0.9.0",
				Addr:             "127.0.0.1:17890",
				RootPath:         `C:\workspace`,
				JournalRetention: 256,
				UptimeSeconds:    90,
				Runtime: server.RuntimeStatus{
					Running:           true,
					ActiveConnections: 1,
					TotalRequests:     3,
					ErrorResponses:    0,
					Sessions:          1,
					ActiveSessions:    1,
					OpenHandles:       2,
					Nodes:             4,
				},
			},
			Health: server.HealthStatus{
				OK:     true,
				Status: "ready",
				Checks: map[string]string{"server": "ok", "workspace": "ok", "workspace_watcher": "disabled"},
			},
			Sessions: []server.SessionInfo{{
				ID:               1001,
				ClientInstanceID: "developer-mount-ui",
				State:            "active",
				ExpiresAt:        expires,
			}},
			Logs:         []string{"devmount server listening on 127.0.0.1:17890 root=C:\\workspace"},
			TLS:          true,
			WorkspaceID:  "lab-workspace",
			ScheduleAddr: "127.0.0.1:17900",
		},
	}
	plain := stripANSI(Render(screen))
	for _, want := range []string{
		"Developer Mount 服务端",
		"127.0.0.1:17890",
		"00:01:30",
		"总览",
		"就绪",
		"请求 3",
		"会话 1/1",
		`C:\workspace`,
		"TLS 启用",
		"0.9.0",
		"监视 已关闭",
		"lab-workspace",
		"127.0.0.1:17900",
		"1001",
		"developer-mount-ui",
		"活跃",
		"18:42:01",
		"listening on 127.0.0.1:17890",
		"q 退出",
		"2 运行",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q\n%s", want, plain)
		}
	}
	if strings.Contains(plain, token) {
		t.Fatalf("token is visible\n%s", plain)
	}
	assertFrame(t, plain, 99, 31)

	ApplyKey(&screen, "2")
	runtime := stripANSI(Render(screen))
	for _, want := range []string{"运行", "Hello", "建会话", "属性命中", "读超时", "句柄 2"} {
		if !strings.Contains(runtime, want) {
			t.Fatalf("runtime missing %q\n%s", want, runtime)
		}
	}
	if strings.Contains(runtime, "developer-mount-ui") {
		t.Fatalf("runtime page still shows the session table\n%s", runtime)
	}
	assertFrame(t, runtime, 99, 31)

	screen.Help = true
	help := stripANSI(Render(screen))
	if !strings.Contains(help, "认证令牌不会显示") || !strings.Contains(help, "Ctrl+C") {
		t.Fatalf("help = %s", help)
	}
	assertFrame(t, help, 99, 31)
	screen.Help = false
	screen.Width = 80
	screen.Height = 24
	screen.Help = false
	screen.Page = 0
	assertFrame(t, stripANSI(Render(screen)), 79, 23)

	screen.Width = 40
	screen.Height = 12
	small := stripANSI(Render(screen))
	if !strings.Contains(small, "窗口太小") || !strings.Contains(small, "q 退出") {
		t.Fatalf("small = %s", small)
	}
}

func TestApplyKeySelectAndLog(t *testing.T) {
	screen := Screen{}
	if ApplyKey(&screen, "?") || !screen.Help {
		t.Fatalf("help = %v", screen.Help)
	}
	ApplyKey(&screen, "esc")
	if screen.Help {
		t.Fatal("help stayed open")
	}
	ApplyKey(&screen, "2")
	if screen.Page != 1 {
		t.Fatalf("page = %d", screen.Page)
	}
	ApplyKey(&screen, "1")
	if screen.Page != 0 {
		t.Fatalf("page = %d", screen.Page)
	}
	ApplyKey(&screen, "k")
	if screen.Scroll != 1 {
		t.Fatalf("scroll = %d", screen.Scroll)
	}
	ApplyKey(&screen, "G")
	if screen.Scroll != 0 {
		t.Fatalf("scroll = %d", screen.Scroll)
	}
	if !ApplyKey(&screen, "q") || !ApplyKey(&screen, "ctrl-c") {
		t.Fatal("quit keys were ignored")
	}

	keys, rest := parseKeys([]byte{'1', '2', 0x1b, '[', 'B', 'q'})
	if strings.Join(keys, ",") != "1,2,down,q" || len(rest) != 0 {
		t.Fatalf("keys = %v rest = %q", keys, rest)
	}

	if use, err := Select("auto", false); err != nil || use {
		t.Fatalf("auto pipe = %v %v", use, err)
	}
	if use, err := Select("log", true); err != nil || use {
		t.Fatalf("log = %v %v", use, err)
	}
	if _, err := Select("tui", false); err == nil {
		t.Fatal("tui without a terminal was accepted")
	}

	logs := NewLog()
	for i := 0; i < logLimit+5; i++ {
		if _, err := fmt.Fprintf(logs, "line %d\n", i); err != nil {
			t.Fatalf("Write() error = %v", err)
		}
	}
	if _, err := logs.Write([]byte("partial")); err != nil {
		t.Fatalf("Write(partial) error = %v", err)
	}
	lines := logs.Lines()
	if len(lines) != logLimit || lines[0] != "line 5" || lines[len(lines)-1] != fmt.Sprintf("line %d", logLimit+4) {
		t.Fatalf("lines = %d first %q last %q", len(lines), lines[0], lines[len(lines)-1])
	}
	if _, err := logs.Write([]byte(" done\n")); err != nil {
		t.Fatalf("Write(rest) error = %v", err)
	}
	lines = logs.Lines()
	if lines[len(lines)-1] != "partial done" {
		t.Fatalf("joined line = %q", lines[len(lines)-1])
	}
}

func TestRunRejectsAFile(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "console")
	if err != nil {
		t.Fatalf("CreateTemp() error = %v", err)
	}
	t.Cleanup(func() { _ = file.Close() })
	if err := Run(file, file, Options{}); err == nil {
		t.Fatal("Run() accepted a file")
	}
}

func assertFrame(t *testing.T, plain string, cols, rows int) {
	t.Helper()
	lines := strings.Split(plain, "\n")
	if len(lines) != rows {
		t.Fatalf("lines = %d, want %d", len(lines), rows)
	}
	for i, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		if got := displayWidth(line); got != cols {
			t.Fatalf("line %d width %d, want %d\n%q", i, got, cols, line)
		}
	}
}
