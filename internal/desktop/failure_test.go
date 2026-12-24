package desktop

import (
	"bufio"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"developer-mount/internal/server"
	"developer-mount/internal/winpolicy"
)

func requireFailure(t *testing.T, failure *ConnectionFailure, stage, reason string) {
	t.Helper()
	if failure == nil || failure.Stage != stage || failure.Reason != reason {
		t.Fatalf("got %+v, want %s/%s", failure, stage, reason)
	}
	if _, err := time.Parse(time.RFC3339, failure.At); err != nil {
		t.Fatal(err)
	}
}

func TestCheckRecordsFailureUntilSuccess(t *testing.T) {
	f := newMountFixture(t)
	for _, tc := range []struct {
		stage, reason string
		change        func(*WorkspaceConfig)
	}{
		{"local", "invalid_config", func(c *WorkspaceConfig) { c.Token = "" }},
		{"local", "winfsp_missing", func(*WorkspaceConfig) { lookupWinFsp = func() string { return "" } }},
		{"local", "drive_busy", func(*WorkspaceConfig) { lookupDriveFree = func(string) bool { return false } }},
		{"local", "drive_policy", func(c *WorkspaceConfig) {
			loadDrivePolicy = func() winpolicy.DrivePolicy { return winpolicy.DrivePolicy{Allowed: []string{"Z"}} }
			c.Drive = "V"
		}},
		{"schedule", "workspace_offline", func(c *WorkspaceConfig) { c.WorkspaceID = "unregistered" }},
		{"tls", "tls_config", func(c *WorkspaceConfig) { c.TLS, c.TLSCA = true, filepath.Join(t.TempDir(), "missing.crt") }},
		{"auth", "auth_failed", func(c *WorkspaceConfig) { c.Token = "incorrect-token" }},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			winFsp, drive, policy := lookupWinFsp, lookupDriveFree, loadDrivePolicy
			defer func() { lookupWinFsp, lookupDriveFree, loadDrivePolicy = winFsp, drive, policy }()
			c := f.config
			tc.change(&c)
			if result, err := f.manager.Check(c); err == nil || result.Message == "" {
				t.Fatal("check failed without a message or unexpectedly passed")
			}
			s := f.manager.Status()
			requireFailure(t, s.Failure, tc.stage, tc.reason)
			if s.State != "unmounted" || s.Workspace != (WorkspaceConfig{}) {
				t.Fatal("checking a candidate changed the selected workspace")
			}
			s.Failure.Reason = "modified by caller"
			requireFailure(t, f.manager.Status().Failure, tc.stage, tc.reason)
		})
	}
	if _, err := f.manager.Check(f.config); err != nil || f.manager.Status().Failure != nil {
		t.Fatalf("successful check did not clear last failure: %v", err)
	}
}

func TestFailureStageForTLSAndTimeout(t *testing.T) {
	f := newMountFixture(t)
	cert, key := writeServerCertificate(t, "workspace.invalid")
	cfg, err := server.LoadServerTLSConfig(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv := server.New(ln.Addr().String())
	srv.RootPath, srv.AuthToken, srv.DisableWatch = t.TempDir(), f.config.Token, true
	serveMountTestWorkspace(t, srv, ln)
	c := f.config
	c.Address, c.ScheduleAddr, c.WorkspaceID = ln.Addr().String(), "", ""
	c.TLS, c.TLSCA, c.TLSServerName = true, cert, "wrong.invalid"
	if _, err := f.manager.Check(c); err == nil {
		t.Fatal("check accepted the wrong certificate")
	}
	requireFailure(t, f.manager.Status().Failure, "tls", "tls_failed")
	result, _ := (CheckResult{}).failed("protocol", "handshake_failed", fmt.Errorf("hello: %w", os.ErrDeadlineExceeded))
	requireFailure(t, result.failure, "protocol", "setup_timeout")
}

func TestOlderSuccessfulCheckCannotOverrideFailure(t *testing.T) {
	f := newMountFixture(t)
	blocked, resume := make(chan struct{}), make(chan struct{})
	lookupDriveFree = func(drive string) bool {
		if drive == "W" {
			close(blocked)
			<-resume
		}
		return true
	}
	old := f.config
	old.Drive = "W"
	done := make(chan error, 1)
	go func() { _, err := f.manager.Check(old); done <- err }()
	<-blocked
	newer := f.config
	newer.Token = ""
	_, err := f.manager.Check(newer)
	close(resume)
	if oldErr := <-done; oldErr != nil || err == nil {
		t.Fatalf("old error %v, new error %v", oldErr, err)
	}
	requireFailure(t, f.manager.Status().Failure, "local", "invalid_config")
	if f.manager.checked != nil {
		t.Fatal("cached a superseded check")
	}
}

func TestOlderFailedCheckCannotOverrideMount(t *testing.T) {
	f := newMountFixture(t)
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	old := f.config
	old.Address, old.ScheduleAddr, old.WorkspaceID = ln.Addr().String(), "", ""
	done := make(chan error, 1)
	go func() { _, err := f.manager.Check(old); done <- err }()
	_ = ln.SetDeadline(time.Now().Add(3 * time.Second))
	peer, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if _, err := f.manager.Mount(f.config); err != nil {
		t.Fatal(err)
	}
	_ = peer.Close()
	if err := <-done; err == nil {
		t.Fatal("old handshake unexpectedly succeeded")
	}
	other := f.config
	other.WorkspaceID = "unregistered"
	if _, err := f.manager.Check(other); err == nil {
		t.Fatal("unknown workspace check passed")
	}
	s := f.manager.Status()
	if s.State != "mounted" || s.Workspace.WorkspaceID != f.config.WorkspaceID || s.Failure != nil {
		t.Fatal("another check disturbed a mounted workspace")
	}
}

func TestMountStallTimeoutSetsRemountRequired(t *testing.T) {
	f := newMountFixture(t)
	f.manager.extraEnv = append(f.manager.extraEnv, "DEVMOUNT_STUB_STALL=1")
	s, err := f.manager.Mount(f.config)
	if err == nil || s.State != "error" {
		t.Fatalf("stall stub did not fail the mount: status=%+v err=%v", s, err)
	}
	requireFailure(t, s.Failure, "mount", "remount_required")
}

func TestMountFailureCapturesExitAndReleasesSecrets(t *testing.T) {
	f := newMountFixture(t)
	wrong := f.config
	wrong.Token = "invalid-token"
	s, err := f.manager.Mount(wrong)
	if err == nil {
		t.Fatal("mount accepted wrong token")
	}
	requireFailure(t, s.Failure, "auth", "auth_failed")
	if len(s.Failure.History) == 0 || s.Failure.History[0].Kind != "selected" {
		t.Fatal("authentication error lost the preceding route selection")
	}
	s.Failure.History[0].Kind = "modified"
	if d := f.manager.Diagnostics(); d.Status.Failure.History[0].Kind != "selected" || d.Status.Route != nil || d.Status.Mount != nil {
		t.Fatal("failed check retained live mount data or shared mutable history")
	}
	// The stub writes its args to this path. A missing parent forces
	// immediate exit with both sensitive values in its final stderr line.
	args := f.manager.extraEnv[1]
	f.manager.extraEnv[1] = "DEVMOUNT_ARGS_FILE=" + filepath.Join(t.TempDir(), f.config.Token, f.config.RelayCredential)
	s, err = f.manager.Mount(f.config)
	if err == nil || s.State != "error" {
		t.Fatal("unexpected child exit did not fail the mount")
	}
	requireFailure(t, s.Failure, "mount", "mount_exited")
	if len(s.Failure.History) == 0 || s.Failure.History[0].Kind != "selected" || s.Route != nil {
		t.Fatal("expected historical route events without a live route after exit")
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.LastError, "[REDACTED]") || strings.Contains(string(raw), f.config.Token) ||
		strings.Contains(string(raw), f.config.RelayCredential) || len(f.manager.sensitiveValues) != 0 {
		t.Fatal("missed final output, leaked a secret, or retained credentials")
	}
	if _, err := f.manager.Unmount(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Check(f.config); err != nil {
		t.Fatal(err)
	}
	if s := f.manager.Status(); s.Failure != nil || s.LastError != "" || len(s.Logs) == 0 {
		t.Fatal("successful check left a stale failure or discarded prior output")
	}
	f.manager.extraEnv[1] = args
	if s, err := f.manager.Mount(f.config); err != nil || s.Failure != nil || s.LastError != "" {
		t.Fatalf("retry did not clear failure: %v", err)
	}
	if s, err := f.manager.Unmount(); err != nil || s.Failure != nil || len(f.manager.sensitiveValues) != 0 {
		t.Fatalf("clean shutdown reported failure or retained credentials: %v", err)
	}
}

func TestCaptureOutputDrainsOversizedLine(t *testing.T) {
	const secret = "sensitive-output"
	m := &Manager{sensitiveValues: []string{secret}}
	data := strings.Repeat("x", bufio.MaxScanTokenSize-2) + secret + "\nprocess stopped: " + secret
	m.captureOutput(strings.NewReader(data))
	if len(m.logs) != 1 || m.logs[0] != "process stopped: [REDACTED]" {
		t.Fatal("logged a partial line or missed the final redacted output")
	}
}
