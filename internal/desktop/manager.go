package desktop

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"developer-mount/internal/buildinfo"
	"developer-mount/internal/clientcore"
	"developer-mount/internal/schedule"
)

const (
	defaultAddress = "127.0.0.1:17890"
	defaultDrive   = "V"
	maxLogLines    = 240
)

var (
	applyLaunchAtLoginSetting = applyLaunchAtLogin
	lookupWinFsp              = winFspPath
	lookupDriveFree           = driveAvailable
	lookupMountPoint          = mountPointExists
)

type WorkspaceConfig struct {
	Name             string `json:"name"`
	Address          string `json:"address"`
	Workspace        string `json:"workspace"`
	Token            string `json:"token"`
	TLS              bool   `json:"tls"`
	TLSCA            string `json:"tlsCA,omitempty"`
	TLSServerName    string `json:"tlsServerName,omitempty"`
	TLSInsecure      bool   `json:"tlsInsecure,omitempty"`
	Drive            string `json:"drive"`
	ReadOnly         bool   `json:"readOnly"`
	ClientInstanceID string `json:"clientInstanceId,omitempty"`
	ScheduleAddr     string `json:"scheduleAddr,omitempty"`
	WorkspaceID      string `json:"workspaceId,omitempty"`
	RelayCredential  string `json:"relayCredential,omitempty"`
}

type CheckResult struct {
	OK              bool   `json:"ok"`
	ServerReachable bool   `json:"serverReachable"`
	Authenticated   bool   `json:"authenticated"`
	WorkspaceReady  bool   `json:"workspaceReady"`
	WinFspReady     bool   `json:"winFspReady"`
	DriveAvailable  bool   `json:"driveAvailable"`
	ServerName      string `json:"serverName"`
	ServerVersion   string `json:"serverVersion"`
	ProtocolVersion uint8  `json:"protocolVersion"`
	TLSVersion      string `json:"tlsVersion"`
	LatencyMS       int64  `json:"latencyMs"`
	Message         string `json:"message"`
}

type MountStatus struct {
	State       string          `json:"state"`
	Workspace   WorkspaceConfig `json:"workspace"`
	StartedAt   string          `json:"startedAt,omitempty"`
	LastError   string          `json:"lastError,omitempty"`
	WinFspReady bool            `json:"winFspReady"`
	Logs        []string        `json:"logs,omitempty"`
}

type Preferences struct {
	LaunchAtLogin  bool `json:"launchAtLogin"`
	MinimizeToTray bool `json:"minimizeToTray"`
	Notifications  bool `json:"notifications"`
	AutoReconnect  bool `json:"autoReconnect"`
	VerifyTLS      bool `json:"verifyTLS"`
	WatchWorkspace bool `json:"watchWorkspace"`
	AuditLog       bool `json:"auditLog"`
	ReadOnly       bool `json:"readOnly"`
}

type Diagnostics struct {
	Version     string      `json:"version"`
	Status      MountStatus `json:"status"`
	WinFspPath  string      `json:"winFspPath,omitempty"`
	MountBinary string      `json:"mountBinary,omitempty"`
	GoVersion   string      `json:"goVersion"`
	OS          string      `json:"os"`
	Arch        string      `json:"arch"`
	CheckedAt   string      `json:"checkedAt"`
}

type Manager struct {
	mu              sync.Mutex
	mountBinary     string
	cmd             *exec.Cmd
	stopPipe        io.WriteCloser
	done            chan struct{}
	state           string
	stopping        bool
	workspace       WorkspaceConfig
	startedAt       time.Time
	lastError       string
	logs            []string
	sensitiveValues []string
	preferences     Preferences
	preferencePath  string
	tunnel          *schedule.Endpoint
	extraEnv        []string
}

func NewManager(mountBinary string) *Manager {
	manager := &Manager{
		mountBinary: mountBinary,
		state:       "unmounted",
		preferences: defaultPreferences(),
	}
	manager.preferencePath = defaultPreferencePath()
	manager.loadPreferences()
	return manager
}

func defaultPreferences() Preferences {
	return Preferences{
		LaunchAtLogin:  false,
		MinimizeToTray: false,
		Notifications:  true,
		AutoReconnect:  true,
		VerifyTLS:      true,
		WatchWorkspace: true,
		AuditLog:       true,
	}
}

func defaultPreferencePath() string {
	root, err := os.UserConfigDir()
	if err != nil || root == "" {
		return ""
	}
	return filepath.Join(root, "DeveloperMount", "settings.json")
}

func (m *Manager) loadPreferences() {
	if m.preferencePath == "" {
		return
	}
	data, err := os.ReadFile(m.preferencePath)
	if err != nil {
		return
	}
	var preferences Preferences
	if json.Unmarshal(data, &preferences) == nil {
		m.preferences = preferences
	}
}

func (m *Manager) Preferences() Preferences {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.preferences
}

func (m *Manager) ReconcileLaunchAtLogin() error {
	preferences := m.Preferences()
	if err := applyLaunchAtLoginSetting(preferences.LaunchAtLogin); err != nil {
		return fmt.Errorf("同步登录启动设置: %w", err)
	}
	return nil
}

func (m *Manager) SavePreferences(preferences Preferences) error {
	if err := applyLaunchAtLoginSetting(preferences.LaunchAtLogin); err != nil {
		return fmt.Errorf("更新登录启动设置: %w", err)
	}
	m.mu.Lock()
	m.preferences = preferences
	path := m.preferencePath
	m.mu.Unlock()
	if path == "" {
		return errors.New("无法确定设置目录")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("创建设置目录: %w", err)
	}
	data, err := json.MarshalIndent(preferences, "", "  ")
	if err != nil {
		return fmt.Errorf("编码设置: %w", err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("保存设置: %w", err)
	}
	return nil
}

func (m *Manager) Check(config WorkspaceConfig) (CheckResult, error) {
	config = normalizeWorkspace(config)
	result := CheckResult{
		WinFspReady:    lookupWinFsp() != "",
		DriveAvailable: lookupDriveFree(config.Drive),
	}
	if err := validateWorkspace(config); err != nil {
		result.Message = err.Error()
		return result, err
	}
	if !result.WinFspReady {
		err := errors.New("未检测到 WinFsp，请先安装 WinFsp 2.x")
		result.Message = err.Error()
		return result, err
	}
	if !result.DriveAvailable {
		err := fmt.Errorf("盘符 %s: 已被占用", config.Drive)
		result.Message = err.Error()
		return result, err
	}

	dialAddr, endpoint, err := m.openScheduledEndpoint(config)
	if err != nil {
		result.Message = err.Error()
		return result, err
	}
	if endpoint != nil {
		defer endpoint.Close()
	}

	client := clientcore.New(dialAddr)
	client.DialTimeout = 5 * time.Second
	client.RequestTimeout = 5 * time.Second
	if config.TLS {
		tlsConfig, err := clientcore.LoadTLSConfig(config.TLSCA, tlsServerName(config), config.TLSInsecure)
		if err != nil {
			result.Message = err.Error()
			return result, err
		}
		client.TLSConfig = tlsConfig
	}

	started := time.Now()
	if err := client.Connect(); err != nil {
		err = fmt.Errorf("连接服务器失败: %w", err)
		result.Message = err.Error()
		return result, err
	}
	result.ServerReachable = true
	defer client.Close()

	hello, err := client.Hello()
	if err != nil {
		err = fmt.Errorf("协议握手失败: %w", err)
		result.Message = err.Error()
		return result, err
	}
	result.ServerName = hello.ServerName
	result.ServerVersion = hello.ServerVersion
	result.ProtocolVersion = hello.SelectedProtocolVersion

	auth, err := client.Auth(config.Token)
	if err != nil {
		err = fmt.Errorf("身份验证失败: %w", err)
		result.Message = err.Error()
		return result, err
	}
	result.Authenticated = auth.Authenticated
	instanceID := config.ClientInstanceID
	if instanceID == "" {
		instanceID = "developer-mount-ui-check"
	}
	if _, err := client.CreateSession(instanceID, 30); err != nil {
		err = fmt.Errorf("创建会话失败: %w", err)
		result.Message = err.Error()
		return result, err
	}
	if _, err := client.Heartbeat(); err != nil {
		err = fmt.Errorf("会话检查失败: %w", err)
		result.Message = err.Error()
		return result, err
	}
	if _, err := client.GetAttr(client.RootNodeID); err != nil {
		err = fmt.Errorf("工作区不可用: %w", err)
		result.Message = err.Error()
		return result, err
	}
	result.WorkspaceReady = true
	result.LatencyMS = maxInt64(1, time.Since(started).Milliseconds())
	if connection, ok := client.Conn.(*tls.Conn); ok {
		state := connection.ConnectionState()
		result.TLSVersion = tlsVersionName(state.Version)
	}
	result.OK = true
	result.Message = "连接、身份、WinFsp 与盘符检查均已通过"
	return result, nil
}

func (m *Manager) Mount(config WorkspaceConfig) (MountStatus, error) {
	config = normalizeWorkspace(config)
	if _, err := m.Check(config); err != nil {
		return m.Status(), err
	}
	binary, err := m.resolveMountBinary()
	if err != nil {
		return m.Status(), err
	}
	dialAddr, endpoint, err := m.openScheduledEndpoint(config)
	if err != nil {
		return m.Status(), err
	}
	kept := false
	if endpoint != nil {
		defer func() {
			if !kept {
				_ = endpoint.Close()
			}
		}()
	}

	m.mu.Lock()
	if m.cmd != nil {
		m.mu.Unlock()
		return m.Status(), errors.New("已有工作区正在挂载")
	}
	args := mountCommandArgs(config, dialAddr)
	command := exec.Command(binary, args...)
	command.Env = append(os.Environ(), "DEVMOUNT_AUTH_TOKEN="+config.Token, "DEVMOUNT_STOP_ON_STDIN_CLOSE=1")
	if len(m.extraEnv) > 0 {
		command.Env = append(command.Env, m.extraEnv...)
	}
	configureBackgroundCommand(command)
	stopPipe, err := command.StdinPipe()
	if err != nil {
		m.mu.Unlock()
		return m.Status(), fmt.Errorf("创建卸载通知管道: %w", err)
	}
	stdout, stdoutErr := command.StdoutPipe()
	stderr, stderrErr := command.StderrPipe()
	if stdoutErr != nil || stderrErr != nil {
		_ = stopPipe.Close()
		m.mu.Unlock()
		return m.Status(), errors.New("无法捕获挂载进程输出")
	}
	m.state = "connecting"
	m.workspace = sanitizeWorkspace(config)
	m.startedAt = time.Now()
	m.lastError = ""
	m.logs = nil
	m.addSensitiveValue(config.Token)
	m.addSensitiveValue(config.RelayCredential)
	m.stopping = false
	m.done = make(chan struct{})
	done := m.done
	m.cmd = command
	if err := command.Start(); err != nil {
		m.cmd = nil
		m.state = "error"
		m.lastError = err.Error()
		m.mu.Unlock()
		return m.Status(), fmt.Errorf("启动挂载进程: %w", err)
	}
	m.stopPipe = stopPipe
	m.tunnel = endpoint
	kept = true
	m.mu.Unlock()

	go m.captureOutput(stdout)
	go m.captureOutput(stderr)
	go m.waitForProcess(command, done)

	deadline := time.NewTimer(10 * time.Second)
	ticker := time.NewTicker(120 * time.Millisecond)
	defer deadline.Stop()
	defer ticker.Stop()
	for {
		select {
		case <-done:
			status := m.Status()
			if status.LastError == "" {
				status.LastError = "挂载进程已退出"
			}
			return status, errors.New(status.LastError)
		case <-ticker.C:
			if lookupMountPoint(config.Drive) {
				m.mu.Lock()
				if m.cmd == command && !m.stopping {
					m.state = "mounted"
				}
				m.mu.Unlock()
				return m.Status(), nil
			}
		case <-deadline.C:
			_ = stopMountProcess(command, stopPipe, done)
			return m.Status(), fmt.Errorf("等待 %s: 挂载超时", config.Drive)
		}
	}
}

func (m *Manager) Unmount() (MountStatus, error) {
	m.mu.Lock()
	command := m.cmd
	stopPipe := m.stopPipe
	done := m.done
	if command == nil {
		m.state = "unmounted"
		m.mu.Unlock()
		return m.Status(), nil
	}
	m.stopping = true
	m.state = "unmounting"
	m.mu.Unlock()

	err := stopMountProcess(command, stopPipe, done)
	status := m.Status()
	if err == nil && status.State == "error" {
		err = errors.New(status.LastError)
	}
	return status, err
}

// Keep the tunnel available while WinFsp drains callbacks and the child flushes
// dirty files. Older child binaries may ignore the EOF and need a forced stop.
func stopMountProcess(command *exec.Cmd, stopPipe io.WriteCloser, done <-chan struct{}) error {
	if stopPipe != nil {
		_ = stopPipe.Close()
		select {
		case <-done:
			return nil
		case <-time.After(15 * time.Second):
		}
	}
	if err := command.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("停止挂载进程: %w", err)
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			return errors.New("卸载超时")
		}
	}
	if stopPipe != nil {
		return errors.New("卸载超时，已强制停止挂载进程，部分写入可能未完成")
	}
	return nil
}

func (m *Manager) OpenWorkspace() error {
	status := m.Status()
	if status.State != "mounted" {
		return errors.New("工作区尚未挂载")
	}
	return openWorkspacePath(status.Workspace.Drive + ":\\")
}

func (m *Manager) Status() MountStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	logs := append([]string(nil), m.logs...)
	return MountStatus{
		State:       m.state,
		Workspace:   m.workspace,
		StartedAt:   formatTime(m.startedAt),
		LastError:   m.lastError,
		WinFspReady: lookupWinFsp() != "",
		Logs:        logs,
	}
}

func (m *Manager) Diagnostics() Diagnostics {
	return Diagnostics{
		Version:     buildinfo.Version,
		Status:      m.Status(),
		WinFspPath:  lookupWinFsp(),
		MountBinary: m.mountBinaryPath(),
		GoVersion:   runtime.Version(),
		OS:          runtime.GOOS,
		Arch:        runtime.GOARCH,
		CheckedAt:   time.Now().Format(time.RFC3339),
	}
}

func (m *Manager) Shutdown() {
	_, _ = m.Unmount()
}

func (m *Manager) waitForProcess(command *exec.Cmd, done chan struct{}) {
	err := command.Wait()
	var endpoint *schedule.Endpoint
	m.mu.Lock()
	if m.cmd == command {
		endpoint, m.tunnel = m.tunnel, nil
		m.cmd = nil
		if m.stopping && (err == nil || m.stopPipe == nil) {
			m.state = "unmounted"
			m.lastError = ""
		} else {
			m.state = "error"
			if err != nil {
				m.lastError = cleanProcessError(err, m.logs)
			} else {
				m.lastError = "挂载进程意外退出"
			}
		}
		m.stopping = false
		m.stopPipe = nil
	}
	m.mu.Unlock()
	if endpoint != nil {
		_ = endpoint.Close()
	}
	close(done)
}

func (m *Manager) captureOutput(stream interface{ Read([]byte) (int, error) }) {
	scanner := bufio.NewScanner(stream)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		m.mu.Lock()
		line = redactSensitiveValues(line, m.sensitiveValues)
		m.logs = append(m.logs, line)
		if len(m.logs) > maxLogLines {
			m.logs = append([]string(nil), m.logs[len(m.logs)-maxLogLines:]...)
		}
		m.mu.Unlock()
	}
}

func (m *Manager) addSensitiveValue(value string) {
	value = strings.TrimSpace(value)
	if value == "" {
		return
	}
	for _, existing := range m.sensitiveValues {
		if existing == value {
			return
		}
	}
	m.sensitiveValues = append(m.sensitiveValues, value)
}

func redactSensitiveValues(text string, sensitiveValues []string) string {
	for _, value := range sensitiveValues {
		if value != "" {
			text = strings.ReplaceAll(text, value, "[REDACTED]")
		}
	}
	return text
}

func (m *Manager) resolveMountBinary() (string, error) {
	if path := m.mountBinaryPath(); path != "" {
		return path, nil
	}
	return "", errors.New("未找到 devmount-winfsp.exe，请先运行构建脚本")
}

func (m *Manager) mountBinaryPath() string {
	candidates := []string{m.mountBinary}
	if executable, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(executable), "devmount-winfsp.exe"))
	}
	candidates = append(candidates, filepath.Join("dist", "devmount-winfsp.exe"))
	if path, err := exec.LookPath("devmount-winfsp.exe"); err == nil {
		candidates = append(candidates, path)
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		absolute, err := filepath.Abs(candidate)
		if err != nil {
			continue
		}
		if info, err := os.Stat(absolute); err == nil && !info.IsDir() {
			return absolute
		}
	}
	return ""
}

func normalizeWorkspace(config WorkspaceConfig) WorkspaceConfig {
	config.Name = strings.TrimSpace(config.Name)
	config.Address = strings.TrimSpace(config.Address)
	config.Workspace = strings.TrimSpace(config.Workspace)
	config.Token = strings.TrimSpace(config.Token)
	config.Drive = strings.ToUpper(strings.TrimSuffix(strings.TrimSpace(config.Drive), ":"))
	config.TLSCA = strings.TrimSpace(config.TLSCA)
	config.TLSServerName = strings.TrimSpace(config.TLSServerName)
	config.ScheduleAddr = strings.TrimSpace(config.ScheduleAddr)
	config.WorkspaceID = strings.TrimSpace(config.WorkspaceID)
	config.RelayCredential = strings.TrimSpace(config.RelayCredential)
	if config.Name == "" {
		config.Name = "devmount"
	}
	if config.Address == "" {
		config.Address = defaultAddress
	}
	if config.Workspace == "" {
		config.Workspace = "/"
	}
	if config.Drive == "" {
		config.Drive = defaultDrive
	}
	return config
}

func sanitizeWorkspace(config WorkspaceConfig) WorkspaceConfig {
	config.Token = ""
	config.RelayCredential = ""
	return config
}

func validateWorkspace(config WorkspaceConfig) error {
	if len(config.Name) > 64 {
		return errors.New("工作区名称不能超过 64 个字符")
	}
	if _, _, err := net.SplitHostPort(config.Address); err != nil {
		return fmt.Errorf("服务器地址必须使用 host:port 格式: %w", err)
	}
	if config.ScheduleAddr != "" || config.WorkspaceID != "" {
		if config.ScheduleAddr == "" || config.WorkspaceID == "" {
			return errors.New("调度地址和工作区标识需要同时填写")
		}
		if _, _, err := net.SplitHostPort(config.ScheduleAddr); err != nil {
			return fmt.Errorf("调度地址必须使用 host:port 格式: %w", err)
		}
	}
	if config.Token == "" {
		return errors.New("请输入认证令牌")
	}
	if len(config.Drive) != 1 || config.Drive[0] < 'A' || config.Drive[0] > 'Z' {
		return errors.New("请选择有效盘符")
	}
	if config.TLSInsecure && !config.TLS {
		return errors.New("仅在启用 TLS 时才能跳过证书验证")
	}
	return nil
}

func mountCommandArgs(config WorkspaceConfig, dialAddr string) []string {
	args := []string{
		"-addr", dialAddr,
		"-client-instance", "developer-mount-ui",
		"-op", "mount",
		"-mount-point", config.Drive + ":",
	}
	if config.ReadOnly {
		args = append(args, "-read-only")
	}
	serverName := config.TLSServerName
	if config.TLS && serverName == "" {
		serverName = tlsServerName(config)
	}
	if config.TLSCA != "" {
		args = append(args, "-tls-ca", config.TLSCA)
	}
	if serverName != "" {
		args = append(args, "-tls-server-name", serverName)
	}
	if config.TLSInsecure {
		args = append(args, "-tls-insecure-skip-verify")
	}
	return args
}

// tlsServerName is the certificate name for this workspace. Scheduled mounts
// dial a local endpoint, so an empty override uses the host from Address.
func tlsServerName(config WorkspaceConfig) string {
	if config.TLSServerName != "" {
		return config.TLSServerName
	}
	host, _, err := net.SplitHostPort(config.Address)
	if err != nil {
		return ""
	}
	return host
}

func usesSchedule(config WorkspaceConfig) bool {
	return config.ScheduleAddr != "" && config.WorkspaceID != ""
}

func (m *Manager) openScheduledEndpoint(config WorkspaceConfig) (string, *schedule.Endpoint, error) {
	if !usesSchedule(config) {
		return config.Address, nil, nil
	}
	endpoint, err := schedule.OpenLocalEndpoint(context.Background(), schedule.JoinConfig{
		SchedAddr:   config.ScheduleAddr,
		WorkspaceID: config.WorkspaceID,
	})
	if err != nil {
		return "", nil, fmt.Errorf("连接调度服务失败: %w", err)
	}
	if _, _, err := net.SplitHostPort(endpoint.Addr); err != nil {
		_ = endpoint.Close()
		return "", nil, fmt.Errorf("本地端点地址无效: %w", err)
	}
	return endpoint.Addr, endpoint, nil
}

func driveAvailable(drive string) bool {
	drive = strings.ToUpper(strings.TrimSuffix(strings.TrimSpace(drive), ":"))
	if len(drive) != 1 {
		return false
	}
	_, err := os.Stat(drive + ":\\")
	return errors.Is(err, os.ErrNotExist)
}

func mountPointExists(drive string) bool {
	_, err := os.Stat(strings.ToUpper(strings.TrimSuffix(drive, ":")) + ":\\")
	return err == nil
}

func winFspPath() string {
	candidates := []string{
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "WinFsp"),
		filepath.Join(os.Getenv("ProgramFiles"), "WinFsp"),
		`C:\Program Files (x86)\WinFsp`,
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate
		}
	}
	return ""
}

func tlsVersionName(version uint16) string {
	switch version {
	case tls.VersionTLS13:
		return "TLS 1.3"
	case tls.VersionTLS12:
		return "TLS 1.2"
	default:
		return ""
	}
}

func formatTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.Format(time.RFC3339)
}

func cleanProcessError(err error, logs []string) string {
	if len(logs) > 0 {
		return logs[len(logs)-1]
	}
	return err.Error()
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
