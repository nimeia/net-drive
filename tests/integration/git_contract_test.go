package integration

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"developer-mount/internal/clientcore"
	"developer-mount/internal/mountcore"
	"developer-mount/internal/protocol"
)

func TestGitMkdirExistingIsAlreadyExistsThroughMount(t *testing.T) {
	root := t.TempDir()
	cli := newConnectedClient(t, root, 64)
	mount := mountcore.New(cli, mountcore.Options{RootNodeID: cli.RootNodeID, VolumeName: "workspace"})

	if _, err := mount.CreateDirectory("/.git"); err != nil {
		t.Fatalf("CreateDirectory(.git) error = %v", err)
	}
	_, err := mount.CreateDirectory("/.git")
	if !errors.Is(err, mountcore.ErrAlreadyExists) {
		t.Fatalf("duplicate mkdir .git error = %v, want ErrAlreadyExists", err)
	}
	if strings.Contains(strings.ToLower(err.Error()), "permission") {
		t.Fatalf("duplicate mkdir mapped to permission: %v", err)
	}
	var protocolErr *clientcore.ProtocolError
	if errors.As(err, &protocolErr) && protocolErr.Code == protocol.ErrAccessDenied {
		t.Fatalf("duplicate mkdir mapped to access denied: %v", err)
	}
}

func TestGitAddCommitStatusDiffAgainstServedWorkspace(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	root := t.TempDir()
	cli := newConnectedClient(t, root, 64)
	mount := mountcore.New(cli, mountcore.Options{RootNodeID: cli.RootNodeID, VolumeName: "workspace"})

	created, err := mount.Create("/hello.go", false)
	if err != nil {
		t.Fatalf("Create(hello.go) error = %v", err)
	}
	if _, err := mount.Write(created.HandleID, 0, []byte("package hello\n")); err != nil {
		t.Fatalf("Write(hello.go) error = %v", err)
	}
	if err := mount.Flush(created.HandleID); err != nil {
		t.Fatalf("Flush(hello.go) error = %v", err)
	}
	if err := mount.Close(created.HandleID); err != nil {
		t.Fatalf("Close(hello.go) error = %v", err)
	}

	runGit := func(t *testing.T, args ...string) string {
		t.Helper()
		args = append([]string{"-c", "safe.directory=*"}, args...)
		cmd := exec.Command(git, args...)
		cmd.Dir = root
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

	runGit(t, "-c", "init.defaultBranch=main", "init")
	runGit(t, "add", "hello.go")
	runGit(t, "-c", "user.name=DevMount", "-c", "user.email=devmount@example.com", "commit", "-m", "add hello.go")
	status := runGit(t, "status", "--porcelain")
	if strings.TrimSpace(status) != "" {
		t.Fatalf("git status after commit = %q, want empty", status)
	}
	t.Logf("git status after commit:%s", status)

	opened, err := mount.OpenWrite("/hello.go", false)
	if err != nil {
		t.Fatalf("OpenWrite(hello.go) error = %v", err)
	}
	if _, err := mount.Write(opened.HandleID, 0, []byte("package hello\nfunc Hi() {}\n")); err != nil {
		t.Fatalf("Write(edit) error = %v", err)
	}
	if err := mount.Flush(opened.HandleID); err != nil {
		t.Fatalf("Flush(edit) error = %v", err)
	}
	if err := mount.Close(opened.HandleID); err != nil {
		t.Fatalf("Close(edit) error = %v", err)
	}

	diff := runGit(t, "diff")
	if !strings.Contains(diff, "func Hi()") {
		t.Fatalf("git diff missing edit:\n%s", diff)
	}
	status = runGit(t, "status", "--porcelain")
	if !strings.Contains(status, "hello.go") {
		t.Fatalf("git status missing hello.go: %q", status)
	}
	t.Logf("git status after edit:%s", status)
	t.Logf("git diff after edit:\n%s", diff)

	if letter := strings.TrimSpace(os.Getenv("DEVMOUNT_TEST_DRIVE")); letter != "" {
		drive := strings.TrimRight(letter, `:\`) + `:\`
		cmd := exec.Command(git, "status", "--porcelain")
		cmd.Dir = drive
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git status on %s: %v\n%s", drive, err, out)
		}
	}
}
