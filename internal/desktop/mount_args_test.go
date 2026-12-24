package desktop

import (
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"developer-mount/internal/schedule"
	"developer-mount/internal/server"
)

func TestMain(m *testing.M) {
	if os.Getenv("DEVMOUNT_STUB_MOUNT") == "1" {
		if os.Getenv("DEVMOUNT_STUB_STALL") == "1" {
			fmt.Fprintln(os.Stderr, "remount_required: stall timeout after 15s")
			os.Exit(1)
		}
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

type mountFixture struct {
	manager    *Manager
	config     WorkspaceConfig
	scheduler  *schedule.Service
	argsFile   string
	serverAddr string
}

func newMountFixture(t *testing.T) mountFixture {
	t.Helper()
	return newMountFixtureWithCandidates(t, nil, nil)
}

func newMountFixtureWithCandidates(t *testing.T, tcp, udp []string) mountFixture {
	t.Helper()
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
	scheduler := schedule.NewService()
	go func() { _ = scheduler.Serve(schedLn) }()

	registration, err := schedule.ServeWorkspace(t.Context(), schedule.JoinConfig{
		SchedAddr:    schedLn.Addr().String(),
		WorkspaceID:  workspaceID,
		Credential:   relayCredential,
		BridgeAddr:   serverLn.Addr().String(),
		AdvertiseTCP: tcp,
		AdvertiseUDP: udp,
	})
	if err != nil {
		t.Fatalf("ServeWorkspace() error = %v", err)
	}
	t.Cleanup(func() { _ = registration.Close() })

	argsFile := filepath.Join(t.TempDir(), "mount-args.txt")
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

	config := WorkspaceConfig{
		Name:            "devmount",
		Address:         "203.0.113.10:17890",
		Workspace:       "/workspace",
		Token:           mountToken,
		Drive:           "V",
		ScheduleAddr:    schedLn.Addr().String(),
		WorkspaceID:     workspaceID,
		RelayCredential: relayCredential,
	}
	return mountFixture{manager: manager, config: config, scheduler: scheduler, argsFile: argsFile, serverAddr: serverLn.Addr().String()}
}

func TestMountAppliesNetworkVolumePreference(t *testing.T) {
	f := newMountFixture(t)
	f.manager.preferences.NetworkVolume = true
	if _, err := f.manager.Mount(f.config); err != nil {
		t.Fatalf("Mount() error = %v", err)
	}
	data, err := os.ReadFile(f.argsFile)
	if err != nil {
		t.Fatal(err)
	}
	args := string(data)
	if !strings.Contains(args, "-network-volume") {
		t.Fatalf("mount with NetworkVolume preference omitted -network-volume:\n%s", args)
	}
	if strings.Contains(args, "-volume-prefix") {
		t.Fatalf("mount passed -volume-prefix:\n%s", args)
	}
}

func TestMountArgumentsUseLocalEndpoint(t *testing.T) {
	f := newMountFixture(t)
	manager, argsFile := f.manager, f.argsFile
	status, err := manager.Mount(f.config)
	if err != nil {
		t.Fatalf("Mount() status=%+v error=%v", status, err)
	}
	if got := len(f.scheduler.Snapshot().Sessions); got != 2 {
		t.Fatalf("mount without prior check used %d routes, want separate check and mount", got)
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
	if dialAddr == f.serverAddr || dialAddr == f.config.WorkspaceID {
		t.Fatalf("-addr = %q, want the local endpoint", dialAddr)
	}
	if strings.Contains(string(data), f.config.Token) || strings.Contains(string(data), f.config.RelayCredential) || strings.Contains(string(data), f.config.WorkspaceID) {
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

func TestScheduledCheckConsumedByNextMount(t *testing.T) {
	f := newMountFixture(t)
	if _, err := f.manager.Check(f.config); err != nil {
		t.Fatal(err)
	}
	f.config.Drive = "w:"
	f.config.ReadOnly = true
	status, err := f.manager.Mount(f.config)
	if err != nil || status.Workspace.Drive != "W" || !status.Workspace.ReadOnly {
		t.Fatalf("mount did not apply the final drive and mode: %v", err)
	}
	sessions := f.scheduler.Snapshot().Sessions
	if len(sessions) != 2 || sessions[0].Ticket == sessions[1].Ticket {
		t.Fatalf("expected exactly two independent routes for Check and Mount, got %d", len(sessions))
	}
	if f.manager.checked != nil {
		t.Fatal("mount retained a used check")
	}
}

func TestScheduledMountRechecksLocalEnvironment(t *testing.T) {
	for _, what := range []string{"driver", "drive"} {
		t.Run(what, func(t *testing.T) {
			f := newMountFixture(t)
			if _, err := f.manager.Check(f.config); err != nil {
				t.Fatal(err)
			}
			if what == "driver" {
				lookupWinFsp = func() string { return "" }
			} else {
				f.config.Drive = "W"
				lookupDriveFree = func(drive string) bool { return drive != "W" }
			}
			if _, err := f.manager.Mount(f.config); err == nil {
				t.Fatal("mount accepted a failed local check")
			}
			if f.manager.checked != nil || len(f.scheduler.Snapshot().Sessions) != 1 {
				t.Fatal("local failure retained the check or opened another route")
			}
		})
	}
}

func TestScheduledMountRejectsChangedToken(t *testing.T) {
	f := newMountFixture(t)
	if _, err := f.manager.Check(f.config); err != nil {
		t.Fatal(err)
	}
	f.config.Token = "different-token"
	if _, err := f.manager.Mount(f.config); err == nil || strings.Contains(err.Error(), f.config.Token) {
		t.Fatal("expected a redacted authentication failure on token change")
	}
	if f.manager.checked != nil || len(f.scheduler.Snapshot().Sessions) != 2 {
		t.Fatal("failed recheck must consume the old check and avoid a mount route")
	}
}

func TestFailedWorkspaceSwitchDiscardsPreviousCheck(t *testing.T) {
	f := newMountFixture(t)
	if _, err := f.manager.Check(f.config); err != nil {
		t.Fatal(err)
	}
	other := f.config
	other.WorkspaceID = "not-registered"
	if _, err := f.manager.Check(other); err == nil {
		t.Fatal("unregistered workspace passed check")
	}
	if _, err := f.manager.Mount(f.config); err != nil {
		t.Fatal(err)
	}
	if got := len(f.scheduler.Snapshot().Sessions); got != 3 {
		t.Fatalf("original workspace should be checked again after a failed switch, total routes %d, want 3", got)
	}
}

func TestScheduledMountStartupFailureConsumesCheck(t *testing.T) {
	f := newMountFixture(t)
	if _, err := f.manager.Check(f.config); err != nil {
		t.Fatal(err)
	}
	binary := f.manager.mountBinary
	f.manager.mountBinary = filepath.Join(t.TempDir(), "invalid.exe")
	if err := os.WriteFile(f.manager.mountBinary, []byte("not an executable"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Mount(f.config); err == nil {
		t.Fatal("invalid executable started")
	}
	if f.manager.checked != nil || f.manager.tunnel != nil || len(f.manager.sensitiveValues) != 0 {
		t.Fatal("failed mount retained check, tunnel or credentials")
	}
	f.manager.mountBinary = binary
	if _, err := f.manager.Mount(f.config); err != nil {
		t.Fatal(err)
	}
	if got := len(f.scheduler.Snapshot().Sessions); got != 4 {
		t.Fatalf("retry must do a fresh check and mount, total routes %d, want 4", got)
	}
}
