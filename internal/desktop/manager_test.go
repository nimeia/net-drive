package desktop

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNormalizeWorkspaceDefaults(t *testing.T) {
	config := normalizeWorkspace(WorkspaceConfig{
		Name:      "  ",
		Address:   " ",
		Workspace: "",
		Drive:     "v:",
		Token:     " token ",
	})
	if config.Name != "devmount" {
		t.Fatalf("Name = %q, want devmount", config.Name)
	}
	if config.Address != defaultAddress {
		t.Fatalf("Address = %q, want %q", config.Address, defaultAddress)
	}
	if config.Workspace != "/" {
		t.Fatalf("Workspace = %q, want /", config.Workspace)
	}
	if config.Drive != "V" {
		t.Fatalf("Drive = %q, want V", config.Drive)
	}
	if config.Token != "token" {
		t.Fatalf("Token = %q, want trimmed token", config.Token)
	}
}

func TestValidateWorkspaceRejectsUnsafeInput(t *testing.T) {
	valid := WorkspaceConfig{
		Name:      "devmount",
		Address:   "127.0.0.1:17890",
		Workspace: "/",
		Token:     "token",
		Drive:     "V",
	}
	cases := []struct {
		name   string
		mutate func(*WorkspaceConfig)
	}{
		{name: "missing token", mutate: func(config *WorkspaceConfig) { config.Token = "" }},
		{name: "invalid address", mutate: func(config *WorkspaceConfig) { config.Address = "localhost" }},
		{name: "invalid drive", mutate: func(config *WorkspaceConfig) { config.Drive = "VV" }},
		{name: "insecure without TLS", mutate: func(config *WorkspaceConfig) { config.TLSInsecure = true }},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			config := valid
			test.mutate(&config)
			if err := validateWorkspace(config); err == nil {
				t.Fatal("validateWorkspace() error = nil, want failure")
			}
		})
	}
}

func TestSanitizeWorkspaceRemovesToken(t *testing.T) {
	config := sanitizeWorkspace(WorkspaceConfig{Token: "secret", RelayCredential: "relay-secret", Name: "devmount"})
	if config.Token != "" {
		t.Fatalf("Token = %q, want empty", config.Token)
	}
	if config.RelayCredential != "" {
		t.Fatalf("RelayCredential = %q, want empty", config.RelayCredential)
	}
	if config.Name != "devmount" {
		t.Fatalf("Name = %q, want devmount", config.Name)
	}
}

func TestScheduledCheckExpiresAndTracksRemoteSettings(t *testing.T) {
	config := normalizeWorkspace(WorkspaceConfig{
		Token: "test-token", Address: "files.example:17890",
		ScheduleAddr: "schedule.example:17900", WorkspaceID: "test",
		TLS: true, TLSCA: filepath.Join(t.TempDir(), "ca.pem"),
	})
	if err := os.WriteFile(config.TLSCA, []byte("first bundle"), 0600); err != nil {
		t.Fatal(err)
	}
	key, ok := checkKey(config)
	if !ok {
		t.Fatal("could not fingerprint config")
	}
	checked := scheduledCheck{key: key, expires: time.Now().Add(checkLifetime)}
	if !checked.matches(config) {
		t.Fatal("identical config rejected")
	}
	for _, change := range []func(*WorkspaceConfig){
		func(c *WorkspaceConfig) { c.WorkspaceID = "other" },
		func(c *WorkspaceConfig) { c.ScheduleAddr = "other.example:17900" },
		func(c *WorkspaceConfig) { c.TLSServerName = "other.example" },
		func(c *WorkspaceConfig) { c.TLSInsecure = true },
		func(c *WorkspaceConfig) { c.TLS = false },
		func(c *WorkspaceConfig) { c.Address = "other.example:17890" },
	} {
		changed := config
		change(&changed)
		if checked.matches(changed) {
			t.Fatal("check incorrectly reused for changed connection settings")
		}
	}
	expired := checked
	expired.expires = time.Now().Add(-time.Second)
	if expired.matches(config) {
		t.Fatal("expired check reused")
	}
	if err := os.WriteFile(config.TLSCA, []byte("replacement bundle"), 0600); err != nil {
		t.Fatal(err)
	}
	if checked.matches(config) {
		t.Fatal("check reused after trust bundle changed")
	}
}

func TestSavePreferencesPersistsJSON(t *testing.T) {
	previous := applyLaunchAtLoginSetting
	applyLaunchAtLoginSetting = func(bool) error { return nil }
	t.Cleanup(func() { applyLaunchAtLoginSetting = previous })
	manager := NewManager("")
	manager.preferencePath = filepath.Join(t.TempDir(), "DeveloperMount", "settings.json")
	preferences := defaultPreferences()
	preferences.LaunchAtLogin = true
	preferences.ReadOnly = true

	if err := manager.SavePreferences(preferences); err != nil {
		t.Fatalf("SavePreferences() error = %v", err)
	}
	data, err := os.ReadFile(manager.preferencePath)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	var decoded Preferences
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if decoded != preferences {
		t.Fatalf("decoded preferences = %#v, want %#v", decoded, preferences)
	}
}

func TestReconcileLaunchAtLoginUsesPersistedPreference(t *testing.T) {
	previous := applyLaunchAtLoginSetting
	called := false
	enabled := false
	applyLaunchAtLoginSetting = func(value bool) error {
		called = true
		enabled = value
		return nil
	}
	t.Cleanup(func() { applyLaunchAtLoginSetting = previous })

	manager := NewManager("")
	manager.preferences.LaunchAtLogin = true
	if err := manager.ReconcileLaunchAtLogin(); err != nil {
		t.Fatalf("ReconcileLaunchAtLogin() error = %v", err)
	}
	if !called || !enabled {
		t.Fatalf("applyLaunchAtLoginSetting called = %v, enabled = %v; want true, true", called, enabled)
	}
}

func TestMountBinaryPathUsesExplicitBinary(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "devmount-winfsp.exe")
	if err := os.WriteFile(binary, []byte("test"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	manager := NewManager(binary)
	if got := manager.mountBinaryPath(); got != binary {
		t.Fatalf("mountBinaryPath() = %q, want %q", got, binary)
	}
}

func TestDiagnosticsRedactsAuthenticationTokenFromCapturedOutput(t *testing.T) {
	const token = "diagnostic-secret-token"
	manager := NewManager("")
	manager.sensitiveValues = []string{token}
	manager.workspace = sanitizeWorkspace(WorkspaceConfig{
		Name:  "devmount",
		Token: token,
	})
	manager.captureOutput(strings.NewReader("mount failed for token " + token + "\n"))
	status := manager.Status()
	if len(status.Logs) != 1 || status.Logs[0] != "mount failed for token [REDACTED]" {
		t.Fatal("captured logs did not redact the token")
	}

	data, err := json.Marshal(manager.Diagnostics())
	if err != nil {
		t.Fatalf("Marshal(Diagnostics()) error = %v", err)
	}
	if strings.Contains(string(data), token) {
		t.Fatalf("diagnostics contain authentication token: %s", data)
	}
	if strings.Contains(string(data), "mount failed") {
		t.Fatal("diagnostics contained raw log text")
	}
}

func TestDiagnosticsExcludesPrivateWorkspaceAndRuntimeFields(t *testing.T) {
	const private = "private-test-value"
	manager := NewManager(filepath.Join(t.TempDir(), private))
	manager.state = "mounted"
	manager.workspace = WorkspaceConfig{
		Name: private, Address: private, Workspace: private, Token: private, Drive: private,
		ClientInstanceID: private, TLSCA: private, TLSServerName: private,
		ScheduleAddr: private, WorkspaceID: private, RelayCredential: private, TLS: true, ReadOnly: true,
	}
	manager.lastError = private
	manager.logs = []string{private}
	report := manager.Diagnostics()
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{private, `"workspace"`, `"lastError"`, `"logs"`, `"token"`, `"winFspPath"`, `"mountBinary"`} {
		if strings.Contains(string(data), field) {
			t.Fatalf("private field %q in shared report", field)
		}
	}
	if report.SchemaVersion != 2 || report.Status.Mount == nil || !report.Status.Mount.Scheduled || !report.Status.Mount.ReadOnly || !report.Status.Mount.TLS {
		t.Fatal("report lost non-identifying configuration flags")
	}
	manager.state = "unmounted"
	if manager.Diagnostics().Status.Mount != nil {
		t.Fatal("shared report included the previous mount's settings")
	}
}

func TestShutdownStopsActiveMountProcess(t *testing.T) {
	if os.Getenv("DEVMOUNT_MANAGER_HELPER_PROCESS") == "1" {
		select {}
	}

	command := exec.Command(os.Args[0], "-test.run=TestShutdownStopsActiveMountProcess")
	command.Env = append(os.Environ(), "DEVMOUNT_MANAGER_HELPER_PROCESS=1")
	if err := command.Start(); err != nil {
		t.Fatalf("Start(helper process) error = %v", err)
	}

	manager := NewManager("")
	done := make(chan struct{})
	manager.cmd = command
	manager.done = done
	manager.state = "mounted"
	go manager.waitForProcess(command, done)

	manager.Shutdown()

	select {
	case <-done:
	default:
		t.Fatal("Shutdown() returned before the mount process exited")
	}
	if status := manager.Status(); status.State != "unmounted" {
		t.Fatalf("Status().State = %q, want unmounted", status.State)
	}
}
