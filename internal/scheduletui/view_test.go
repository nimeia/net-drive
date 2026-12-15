package scheduletui

import (
	"os"
	"strings"
	"testing"
	"time"

	"developer-mount/internal/schedule"
)

func TestRenderShowsRelayStateAndHidesCredential(t *testing.T) {
	const credential = "relay-registration-credential"
	when := time.Date(2026, 12, 4, 18, 41, 7, 0, time.Local)
	opened := when.Add(time.Second)
	now := when.Add(90 * time.Second)
	screen := Screen{
		Addr:    "127.0.0.1:17900",
		Started: when,
		Now:     now,
		Width:   100,
		Height:  32,
		Snap: schedule.Snapshot{
			Workspaces: []schedule.WorkspaceInfo{{
				ID:    "lab-workspace",
				State: "online",
				TCP:   []string{"203.0.113.10:17890"},
				UDP:   []string{"203.0.113.10:40000"},
				Since: when,
			}},
			Sessions: []schedule.SessionInfo{{
				Ticket:      "a1b2c3d4e5f60718",
				WorkspaceID: "lab-workspace",
				Path:        "relay",
				Via:         "tcp",
				Phase:       "relay",
				Opened:      opened,
			}},
			Events: []schedule.Event{
				{At: when, Kind: "register", WorkspaceID: "lab-workspace"},
				{At: opened, Kind: "reject", WorkspaceID: "lab-workspace", Detail: "credential rejected"},
				{At: opened, Kind: "decide", WorkspaceID: "lab-workspace", Path: "relay", Via: "tcp"},
			},
			RelayBytes: 12600,
		},
	}
	plain := stripANSI(Render(screen))
	for _, want := range []string{
		"Developer Mount 中继",
		"127.0.0.1:17900",
		"00:01:30",
		"工作区 1",
		"通路 1",
		"12.3 KB",
		"lab-workspace",
		"在线",
		"18:41:07",
		"tcp 203.0.113.10:17890",
		"a1b2c3d4",
		"等待转发",
		"注册上线",
		"凭据不正确",
		"选择中继",
		"q 退出",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q\n%s", want, plain)
		}
	}
	if strings.Contains(plain, credential) || strings.Contains(plain, "a1b2c3d4e5f60718") {
		t.Fatalf("secret or full ticket is visible\n%s", plain)
	}
	assertFrame(t, plain, screen.Width-1, screen.Height-1)
}

func TestRenderRelayLimits(t *testing.T) {
	snap := schedule.Snapshot{
		Relay: schedule.RelayStats{
			Limits: schedule.RelayLimits{MaxSessions: 10, MaxPerWorkspace: 3, BytesPerSecond: 1 << 20},
			InUse:  4, Rejected: 2,
		},
		Events: []schedule.Event{{Kind: "capacity", WorkspaceID: "lab"}},
	}
	plain := stripANSI(Render(Screen{Width: 120, Height: 28, Snap: snap}))
	for _, want := range []string{"占用 4/10", "每区上限 3", "拒绝 2", "限速 1.0 MB/s", "lab 中继连接数已达上限"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q in %s", want, plain)
		}
	}
	assertFrame(t, plain, 119, 27)
}

func TestRenderEmptyAndHelp(t *testing.T) {
	screen := Screen{Addr: "127.0.0.1:17900", Width: 80, Height: 24, Now: time.Now(), Started: time.Now()}
	plain := stripANSI(Render(screen))
	for _, want := range []string{"还没有工作区注册", "还没有客户端接入", "还没有事件", "0 B"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q\n%s", want, plain)
		}
	}
	assertFrame(t, plain, 79, 23)

	screen.Help = true
	help := stripANSI(Render(screen))
	if !strings.Contains(help, "注册凭据不会显示") || !strings.Contains(help, "Ctrl+C") {
		t.Fatalf("help = %s", help)
	}
	if strings.Contains(help, "还没有工作区注册") {
		t.Fatalf("help still shows the overview\n%s", help)
	}
	assertFrame(t, help, 79, 23)

	screen.Width = 40
	screen.Height = 12
	small := stripANSI(Render(screen))
	if !strings.Contains(small, "窗口太小") || !strings.Contains(small, "q 退出") {
		t.Fatalf("small = %s", small)
	}
}

func TestApplyKeyAndParseKeys(t *testing.T) {
	screen := Screen{Snap: schedule.Snapshot{Events: []schedule.Event{{Kind: "register"}}}}
	if ApplyKey(&screen, "?") || !screen.Help {
		t.Fatalf("help = %v", screen.Help)
	}
	if ApplyKey(&screen, "esc") || screen.Help {
		t.Fatalf("help stayed open")
	}
	ApplyKey(&screen, "k")
	ApplyKey(&screen, "up")
	if screen.Scroll != 2 {
		t.Fatalf("scroll = %d", screen.Scroll)
	}
	ApplyKey(&screen, "j")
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

	keys, rest := parseKeys([]byte{'q', 0x1b, '[', 'A', 3, '?'})
	if strings.Join(keys, ",") != "q,up,ctrl-c,?" || len(rest) != 0 {
		t.Fatalf("keys = %v rest = %q", keys, rest)
	}
	if _, rest = parseKeys([]byte{0x1b}); len(rest) != 1 {
		t.Fatalf("rest = %q", rest)
	}

	if use, err := Select("auto", false); err != nil || use {
		t.Fatalf("auto pipe = %v %v", use, err)
	}
	if use, err := Select("auto", true); err != nil || !use {
		t.Fatalf("auto terminal = %v %v", use, err)
	}
	if use, err := Select("log", true); err != nil || use {
		t.Fatalf("log = %v %v", use, err)
	}
	if _, err := Select("tui", false); err == nil {
		t.Fatal("tui without a terminal was accepted")
	}
	if _, err := Select("gui", true); err == nil {
		t.Fatal("unknown view was accepted")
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
