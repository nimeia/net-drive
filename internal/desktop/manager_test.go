package desktop

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"developer-mount/internal/wincred"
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
	preferences.NetworkVolume = true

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
	if !reflect.DeepEqual(decoded, preferences) {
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

func TestMountCommandArgsIncludeWritebackDir(t *testing.T) {
	args := mountCommandArgs(WorkspaceConfig{Drive: "V", Address: "127.0.0.1:17890", Workspace: "/ws"}, "127.0.0.1:1", writebackDirFor(WorkspaceConfig{Drive: "V", Address: "127.0.0.1:17890", Workspace: "/ws"}))
	found := false
	for i, arg := range args {
		if arg == "-writeback-dir" && i+1 < len(args) && args[i+1] != "" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("writable mount args missing -writeback-dir: %v", args)
	}
	ro := mountCommandArgs(WorkspaceConfig{Drive: "V", Address: "127.0.0.1:17890", ReadOnly: true}, "127.0.0.1:1", writebackDirFor(WorkspaceConfig{Drive: "V", ReadOnly: true}))
	for _, arg := range ro {
		if arg == "-writeback-dir" {
			t.Fatal("read-only mount passed -writeback-dir")
		}
		if arg == "-network-volume" {
			t.Fatal("default disk mount passed -network-volume")
		}
	}
}

func TestExtraMountFlagsIncludeIgnoreAndBandwidth(t *testing.T) {
	args := extraMountFlags(Preferences{ExtraIgnoreDirs: []string{"vendor", "coverage"}, WritebackBytesPerSecond: 512 << 10})
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "-extra-ignore vendor,coverage") {
		t.Fatalf("args missing extra ignore: %v", args)
	}
	if !strings.Contains(joined, "-writeback-bytes-per-second 524288") {
		t.Fatalf("args missing bandwidth: %v", args)
	}
	if extra := extraMountFlags(Preferences{}); len(extra) != 0 {
		t.Fatalf("empty prefs flags = %v", extra)
	}
}

func TestMountCommandArgsNetworkVolume(t *testing.T) {
	disk := mountCommandArgs(WorkspaceConfig{Drive: "V", Address: "127.0.0.1:17890"}, "127.0.0.1:1", "")
	for _, arg := range disk {
		if arg == "-network-volume" || arg == "-volume-prefix" {
			t.Fatalf("disk mount args included %q: %v", arg, disk)
		}
	}
	net := mountCommandArgs(WorkspaceConfig{Drive: "V", Address: "127.0.0.1:17890", NetworkVolume: true}, "127.0.0.1:1", "")
	found := false
	for _, arg := range net {
		if arg == "-network-volume" {
			found = true
		}
		if arg == "-volume-prefix" {
			t.Fatal("network mount passed -volume-prefix; WinFsp generates the prefix")
		}
	}
	if !found {
		t.Fatalf("network mount args missing -network-volume: %v", net)
	}
}

func TestStatusIncludesWritebackEntries(t *testing.T) {
	dir := t.TempDir()
	payload := []byte(`{"entries":[{"path":"/src/main.go","state":"pending","size":12}]}`)
	if err := os.WriteFile(filepath.Join(dir, "status.json"), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	manager := NewManager("")
	manager.state = "mounted"
	manager.writebackDir = dir
	status := manager.Status()
	if len(status.Writeback) != 1 || status.Writeback[0].Path != "/src/main.go" || status.Writeback[0].State != "pending" {
		t.Fatalf("Status().Writeback = %+v", status.Writeback)
	}
	report := manager.Diagnostics()
	if report.Status.Mount == nil || report.Status.Mount.WritebackPending != 1 {
		t.Fatalf("Diagnostics writeback pending = %+v", report.Status.Mount)
	}
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "/src/main.go") {
		t.Fatal("diagnostics leaked writeback path")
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
		ScheduleAddr: private, WorkspaceID: private, RelayCredential: private, TLS: true, ReadOnly: true, NetworkVolume: true,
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
	if report.SchemaVersion != 2 || report.Status.Mount == nil || !report.Status.Mount.Scheduled || !report.Status.Mount.ReadOnly || !report.Status.Mount.TLS || !report.Status.Mount.NetworkVolume {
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

func TestRememberTokenPersistsOutsideSettingsJSON(t *testing.T) {
	previous := applyLaunchAtLoginSetting
	applyLaunchAtLoginSetting = func(bool) error { return nil }
	t.Cleanup(func() { applyLaunchAtLoginSetting = previous })

	secret := "remember-token-secret"
	store := wincred.Memory()
	manager := NewManager("")
	manager.preferencePath = filepath.Join(t.TempDir(), "DeveloperMount", "settings.json")
	manager.tokens = store
	manager.preferences.RememberToken = true
	manager.lastWorkspace = sanitizeWorkspace(WorkspaceConfig{
		Name: "lab", Address: "127.0.0.1:17890", Workspace: "/", Token: secret, Drive: "V",
	})
	if err := store.Put(secret); err != nil {
		t.Fatal(err)
	}
	if err := manager.writeStoredSettings(); err != nil {
		t.Fatalf("writeStoredSettings() error = %v", err)
	}
	data, err := os.ReadFile(manager.preferencePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), secret) {
		t.Fatalf("settings JSON contains token bytes: %s", data)
	}
	if !strings.Contains(string(data), `"rememberToken": true`) {
		t.Fatalf("settings missing rememberToken: %s", data)
	}
	got, ok, err := store.Get()
	if err != nil || !ok || got != secret {
		t.Fatalf("token store Get() = %q ok=%v err=%v", got, ok, err)
	}

	prefs := manager.Preferences()
	prefs.RememberToken = false
	if err := manager.SavePreferences(prefs); err != nil {
		t.Fatalf("SavePreferences() error = %v", err)
	}
	if _, ok, err := store.Get(); err != nil || ok {
		t.Fatalf("opt-out left token in store ok=%v err=%v", ok, err)
	}
	data, err = os.ReadFile(manager.preferencePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), secret) {
		t.Fatalf("settings JSON still contains token: %s", data)
	}
}

func TestTryAutoMountOffDoesNotMountAndWinFspFailureIsNamed(t *testing.T) {
	previous := applyLaunchAtLoginSetting
	applyLaunchAtLoginSetting = func(bool) error { return nil }
	t.Cleanup(func() { applyLaunchAtLoginSetting = previous })
	previousWinFsp := lookupWinFsp
	t.Cleanup(func() { lookupWinFsp = previousWinFsp })

	manager := NewManager("")
	manager.preferencePath = filepath.Join(t.TempDir(), "DeveloperMount", "settings.json")
	manager.tokens = wincred.Memory()
	manager.lastWorkspace = WorkspaceConfig{Name: "lab", Address: "127.0.0.1:17890", Drive: "V"}
	if err := manager.tokens.Put("remember-token-secret"); err != nil {
		t.Fatal(err)
	}

	status, err := manager.TryAutoMount()
	if err != nil {
		t.Fatalf("TryAutoMount() with remember off error = %v", err)
	}
	if status.State != "unmounted" {
		t.Fatalf("remember-off auto-mount state = %q", status.State)
	}

	manager.preferences.RememberToken = true
	lookupWinFsp = func() string { return "" }
	status, err = manager.TryAutoMount()
	if err == nil {
		t.Fatal("TryAutoMount() error = nil, want WinFsp failure")
	}
	if status.Failure == nil || status.Failure.Reason != "winfsp_missing" || status.Failure.Stage != "local" {
		t.Fatalf("auto-mount failure = %+v, want local/winfsp_missing", status.Failure)
	}
}
