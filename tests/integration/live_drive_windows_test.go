//go:build windows

package integration

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"developer-mount/internal/client"
	"developer-mount/internal/mountcore"
	"developer-mount/internal/server"
	"developer-mount/internal/winfsp"
	adapterpkg "developer-mount/internal/winfsp/adapter"
	"golang.org/x/sys/windows"
)

func TestLiveWinFspDriveSaveGitAndDriveType(t *testing.T) {
	if _, err := os.Stat(`C:\Program Files (x86)\WinFsp\bin\winfsp-x64.dll`); err != nil {
		t.Skip("WinFsp DLL is not installed")
	}
	letter := freeDriveLetter(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("seed\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := server.New(ln.Addr().String())
	srv.AuthToken = testAuthToken
	srv.RootPath = root
	srv.DisableWatch = true
	serveTestWorkspace(t, srv, ln)

	cli := client.New(ln.Addr().String())
	if err := cli.Connect(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	if _, err := cli.Hello(); err != nil {
		t.Fatal(err)
	}
	if _, err := cli.Authenticate(testAuthToken); err != nil {
		t.Fatal(err)
	}
	if _, err := cli.CreateSession("live-drive", 60); err != nil {
		t.Fatal(err)
	}

	mount := mountcore.New(cli, mountcore.Options{RootNodeID: cli.RootNodeID, VolumeName: "devmount"})
	t.Cleanup(mount.Stop)
	host := winfsp.NewHost(winfsp.HostConfig{MountPoint: letter + ":"}, adapterpkg.New(mount))
	ctx, cancel := context.WithCancel(context.Background())
	hostErr := make(chan error, 1)
	go func() { hostErr <- host.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-hostErr:
		case <-time.After(10 * time.Second):
		}
	})

	driveRoot := letter + `:\`
	deadline := time.Now().Add(20 * time.Second)
	for {
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("timed out waiting for %s", driveRoot)
		}
		select {
		case err := <-hostErr:
			t.Fatalf("WinFsp mount failed: %v", err)
		default:
		}
		if _, err := os.Stat(driveRoot); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	got := windows.GetDriveType(windows.StringToUTF16Ptr(driveRoot))
	if got != windows.DRIVE_FIXED {
		t.Fatalf("GetDriveType(%s) = %d, want DRIVE_FIXED (%d)", driveRoot, got, windows.DRIVE_FIXED)
	}

	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(git, append([]string{"-c", "safe.directory=*"}, args...)...)
		cmd.Dir = driveRoot
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=DevMount",
			"GIT_AUTHOR_EMAIL=devmount@example.com",
			"GIT_COMMITTER_NAME=DevMount",
			"GIT_COMMITTER_EMAIL=devmount@example.com",
			"GIT_CONFIG_NOSYSTEM=1",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	runGit("-c", "init.defaultBranch=main", "init")

	savePath := filepath.Join(driveRoot, "note.txt")
	tmpPath := filepath.Join(driveRoot, "note.txt.tmp")
	if err := os.WriteFile(tmpPath, []byte("hello from editor\n"), 0o644); err != nil {
		t.Fatalf("write temp: %v", err)
	}

	var (
		statusOut string
		attr      uint32
		statusErr error
		attrErr   error
	)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		cmd := exec.Command(git, "-c", "safe.directory=*", "status", "--porcelain")
		cmd.Dir = driveRoot
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.CombinedOutput()
		statusOut, statusErr = string(out), err
	}()
	go func() {
		defer wg.Done()
		attr, attrErr = windows.GetFileAttributes(windows.StringToUTF16Ptr(filepath.Join(driveRoot, "README.md")))
	}()
	if err := os.Rename(tmpPath, savePath); err != nil {
		t.Fatalf("atomic rename: %v", err)
	}
	wg.Wait()
	if statusErr != nil {
		t.Fatalf("parallel git status: %v\n%s", statusErr, statusOut)
	}
	if attrErr != nil {
		t.Fatalf("parallel GetFileAttributes: %v", attrErr)
	}
	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("temp file remained: %v", err)
	}
	data, err := os.ReadFile(savePath)
	if err != nil || string(data) != "hello from editor\n" {
		t.Fatalf("saved bytes = %q err=%v", data, err)
	}
	runGit("add", "note.txt")
	runGit("-c", "user.name=DevMount", "-c", "user.email=devmount@example.com", "commit", "-m", "save")
	t.Logf("live drive %s: GetDriveType=DRIVE_FIXED git status=%q attrs=%d", letter, strings.TrimSpace(statusOut), attr)
}

func freeDriveLetter(t *testing.T) string {
	t.Helper()
	for _, letter := range []string{"Y", "X", "W", "V", "U", "T", "S", "R"} {
		_, err := os.Stat(letter + `:\`)
		if os.IsNotExist(err) {
			return letter
		}
	}
	t.Skip("no free drive letter for live WinFsp mount")
	return ""
}
