package desktop

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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

	data, err := json.Marshal(manager.Diagnostics())
	if err != nil {
		t.Fatalf("Marshal(Diagnostics()) error = %v", err)
	}
	if strings.Contains(string(data), token) {
		t.Fatalf("diagnostics contain authentication token: %s", data)
	}
	if !strings.Contains(string(data), "[REDACTED]") {
		t.Fatalf("diagnostics do not contain the redaction marker: %s", data)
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
