package desktop

import (
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"developer-mount/internal/schedule"
	"developer-mount/internal/server"
)

func TestMain(m *testing.M) {
	if os.Getenv("DEVMOUNT_STUB_MOUNT") == "1" {
		target := os.Getenv("DEVMOUNT_ARGS_FILE")
		if err := os.WriteFile(target, []byte(strings.Join(os.Args[1:], "\n")), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if os.Getenv("DEVMOUNT_STOP_ON_STDIN_CLOSE") == "1" {
			_, _ = io.Copy(io.Discard, os.Stdin)
			if err := os.WriteFile(target+".stopped", nil, 0o600); err != nil {
				os.Exit(1)
			}
			return
		}
		time.Sleep(2 * time.Minute)
		return
	}
	os.Exit(m.Run())
}

func serveMountTestWorkspace(t *testing.T, srv *server.Server, ln net.Listener) {
	t.Helper()
	// Serve owns a workspace directory handle. Wait for its workers before
	// testing removes the workspace, including when the listener uses TLS.
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
}

func TestMountArgumentsUseLocalEndpoint(t *testing.T) {
	const (
		mountToken      = "integration-test-token"
		relayCredential = "relay-registration-credential"
		workspaceID     = "lab-workspace"
	)
	serverLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	srv := server.New(serverLn.Addr().String())
	srv.RootPath = t.TempDir()
	srv.AuthToken = mountToken
	srv.DisableWatch = true
	serveMountTestWorkspace(t, srv, serverLn)

	schedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	t.Cleanup(func() { _ = schedLn.Close() })
	go func() { _ = schedule.NewService().Serve(schedLn) }()

	registration, err := schedule.ServeWorkspace(t.Context(), schedule.JoinConfig{
		SchedAddr:   schedLn.Addr().String(),
		WorkspaceID: workspaceID,
		Credential:  relayCredential,
		BridgeAddr:  serverLn.Addr().String(),
	})
	if err != nil {
		t.Fatalf("ServeWorkspace() error = %v", err)
	}
	t.Cleanup(func() { _ = registration.Close() })

	argsFile := t.TempDir() + string(os.PathSeparator) + "mount-args.txt"
	previousWinFsp := lookupWinFsp
	previousDrive := lookupDriveFree
	previousMount := lookupMountPoint
	lookupWinFsp = func() string { return `C:\WinFsp` }
	lookupDriveFree = func(string) bool { return true }
	lookupMountPoint = func(string) bool {
		_, statErr := os.Stat(argsFile)
		return statErr == nil
	}
	t.Cleanup(func() {
		lookupWinFsp = previousWinFsp
		lookupDriveFree = previousDrive
		lookupMountPoint = previousMount
	})

	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("Executable() error = %v", err)
	}
	manager := NewManager(executable)
	manager.extraEnv = []string{
		"DEVMOUNT_STUB_MOUNT=1",
		"DEVMOUNT_ARGS_FILE=" + argsFile,
	}
	t.Cleanup(func() { _, _ = manager.Unmount() })

	status, err := manager.Mount(WorkspaceConfig{
		Name:            "devmount",
		Address:         "203.0.113.10:17890",
		Workspace:       "/workspace",
		Token:           mountToken,
		Drive:           "V",
		ScheduleAddr:    schedLn.Addr().String(),
		WorkspaceID:     workspaceID,
		RelayCredential: relayCredential,
	})
	if err != nil {
		t.Fatalf("Mount() status=%+v error=%v", status, err)
	}
	data, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	t.Logf("mount arguments:\n%s", data)
	args := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	dialAddr := ""
	for i := 0; i < len(args)-1; i++ {
		if args[i] == "-addr" {
			dialAddr = args[i+1]
		}
	}
	host, port, err := net.SplitHostPort(dialAddr)
	if err != nil {
		t.Fatalf("mounted -addr %q is not host:port: %v\n%s", dialAddr, err, data)
	}
	if host != "127.0.0.1" || port == "" {
		t.Fatalf("-addr = %q, want a local host:port endpoint", dialAddr)
	}
	if dialAddr == serverLn.Addr().String() || dialAddr == workspaceID {
		t.Fatalf("-addr = %q, want the local endpoint", dialAddr)
	}
	if strings.Contains(string(data), relayCredential) || strings.Contains(string(data), workspaceID) {
		t.Fatalf("mount arguments include scheduling identity:\n%s", data)
	}
	if strings.Contains(string(data), "-tls-") {
		t.Fatalf("plaintext mount arguments enable TLS:\n%s", data)
	}
	if status, err := manager.Unmount(); err != nil || status.State != "unmounted" {
		t.Fatalf("Unmount() status=%+v error=%v", status, err)
	}
	if _, err := os.Stat(argsFile + ".stopped"); err != nil {
		t.Fatalf("mount process did not finish graceful shutdown: %v", err)
	}
}
