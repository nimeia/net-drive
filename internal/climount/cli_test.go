package climount

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestStatusIdleAndMounted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "status.json")
	var stdout, stderr bytes.Buffer
	code := Run([]string{"status"}, Options{StatusPath: path, Stdout: &stdout, Stderr: &stderr})
	if code != ExitOK {
		t.Fatalf("idle status exit = %d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "state=idle") {
		t.Fatalf("idle status output = %q", stdout.String())
	}

	if err := WriteStatus(path, StatusFile{State: "mounted", Drive: "V", Address: "127.0.0.1:17890"}); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	code = Run([]string{"status"}, Options{StatusPath: path, Stdout: &stdout, Stderr: &stderr})
	if code != ExitOK {
		t.Fatalf("mounted status exit = %d", code)
	}
	out := stdout.String()
	if !strings.Contains(out, "state=mounted") || !strings.Contains(out, "drive=V:") || !strings.Contains(out, "127.0.0.1:17890") {
		t.Fatalf("mounted status output = %q", out)
	}

	if err := WriteStatus(path, StatusFile{State: "error", LastError: "token rejected", FailureReason: "auth_failed"}); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	code = Run([]string{"status"}, Options{StatusPath: path, Stdout: &stdout, Stderr: &stderr})
	if code != ExitError {
		t.Fatalf("error status exit = %d, want %d", code, ExitError)
	}
	if !strings.Contains(stdout.String(), "reason=auth_failed") {
		t.Fatalf("error status output = %q", stdout.String())
	}
}

func TestMountUnmountLogs(t *testing.T) {
	dir := t.TempDir()
	statusPath := filepath.Join(dir, "status.json")
	logPath := filepath.Join(dir, "client.log")
	if err := os.WriteFile(logPath, []byte("mount started\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	started := false
	code := Run([]string{"mount", "-mount-point", "V:"}, Options{
		StatusPath:  statusPath,
		MountBinary: filepath.Join(dir, "devmount-winfsp.exe"),
		Stdout:      &stdout,
		Stderr:      &stderr,
		LookPath:    func(string) (string, error) { return filepath.Join(dir, "devmount-winfsp.exe"), nil },
		Run: func(*exec.Cmd) error {
			started = true
			return nil
		},
	})
	if code != ExitOK || !started {
		t.Fatalf("mount exit=%d started=%v stderr=%s", code, started, stderr.String())
	}
	if !strings.Contains(stdout.String(), "connecting") {
		t.Fatalf("mount output = %q", stdout.String())
	}

	if err := WriteStatus(statusPath, StatusFile{State: "mounted", Drive: "V"}); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	code = Run([]string{"unmount"}, Options{StatusPath: statusPath, Stdout: &stdout, Stderr: &stderr})
	if code != ExitOK {
		t.Fatalf("unmount exit = %d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "state=unmounted") {
		t.Fatalf("unmount output = %q", stdout.String())
	}

	stdout.Reset()
	code = Run([]string{"logs"}, Options{LogPath: logPath, Stdout: &stdout, Stderr: &stderr})
	if code != ExitOK || !strings.Contains(stdout.String(), "mount started") {
		t.Fatalf("logs exit=%d out=%q", code, stdout.String())
	}
}

func TestUnknownCommand(t *testing.T) {
	var stderr bytes.Buffer
	if code := Run([]string{"frob"}, Options{Stderr: &stderr}); code != ExitUsage {
		t.Fatalf("exit = %d, want %d", code, ExitUsage)
	}
}
