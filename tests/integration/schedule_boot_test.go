package integration

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSchedulerCommandBoot(t *testing.T) {
	root := moduleRoot(t)
	bin := filepath.Join(t.TempDir(), "devmount-schedule.exe")
	build := exec.Command("go", "build", "-o", bin, "./cmd/devmount-schedule")
	build.Dir = root
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build scheduler: %v\n%s", err, output)
	}

	for i := 1; i <= 2; i++ {
		id := fmt.Sprintf("lab-workspace-%d", i)
		stdout, stderr := bootScheduler(t, bin, id)
		t.Logf("--- boot %d stdout ---\n%s", i, stdout)
		t.Logf("--- boot %d stderr ---\n%s", i, stderr)
		if !strings.Contains(stdout, id) || !strings.Contains(stdout, "online") {
			t.Fatalf("boot %d transcript missing workspace id or online state\nstdout:\n%s\nstderr:\n%s", i, stdout, stderr)
		}
	}
}

func bootScheduler(t *testing.T, bin, workspaceID string) (string, string) {
	t.Helper()
	cmd := exec.Command(bin, "-addr", "127.0.0.1:0")
	var stdout safeBuffer
	var stderr safeBuffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()

	addr := ""
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		text := stdout.String()
		const marker = "listening on "
		if idx := strings.Index(text, marker); idx >= 0 {
			rest := text[idx+len(marker):]
			if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
				addr = strings.TrimSpace(rest[:nl])
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		t.Fatalf("scheduler address %q: %v\nstdout:\n%s\nstderr:\n%s", addr, err, stdout.String(), stderr.String())
	}

	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		t.Fatalf("Dial() error = %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	payload, err := json.Marshal(map[string]string{
		"op":          "register",
		"workspaceId": workspaceID,
		"credential":  "relay-registration-credential",
	})
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	if _, err := conn.Write(append(payload, '\n')); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatalf("ReadString() error = %v", err)
	}
	var response struct {
		OK          bool   `json:"ok"`
		WorkspaceID string `json:"workspaceId"`
		State       string `json:"state"`
		Error       string `json:"error"`
	}
	if err := json.Unmarshal([]byte(line), &response); err != nil {
		t.Fatalf("Unmarshal(%q) error = %v", line, err)
	}
	if !response.OK || response.WorkspaceID != workspaceID || response.State != "online" {
		t.Fatalf("register response = %+v, want %s online", response, workspaceID)
	}

	transcriptDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(transcriptDeadline) {
		text := stdout.String()
		if strings.Contains(text, workspaceID) && strings.Contains(text, "online") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	return stdout.String(), stderr.String()
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd() error = %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}
