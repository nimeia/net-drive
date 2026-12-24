package desktop

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"developer-mount/internal/clientcore"
	"developer-mount/internal/climount"
	"developer-mount/internal/mountcore"
	"developer-mount/internal/protocol"
	"developer-mount/internal/schedule"
	"developer-mount/internal/wincred"
	"developer-mount/internal/winpolicy"
)

const (
	defaultAddress = "127.0.0.1:17890"
	defaultDrive   = "V"
	maxLogLines    = 240
	checkLifetime  = 30 * time.Second
)

var (
	applyLaunchAtLoginSetting = applyLaunchAtLogin
	lookupWinFsp              = winFspPath
	lookupDriveFree           = driveAvailable
	lookupMountPoint          = mountPointExists
	loadDrivePolicy           = winpolicy.Load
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
	NetworkVolume    bool   `json:"networkVolume,omitempty"`
	ClientInstanceID string `json:"clientInstanceId,omitempty"`
	ScheduleAddr     string `json:"scheduleAddr,omitempty"`
	WorkspaceID      string `json:"workspaceId,omitempty"`
	RelayCredential  string `json:"relayCredential,omitempty"`
}

type CheckResult struct {
	OK               bool                       `json:"ok"`
	ServerReachable  bool                       `json:"serverReachable"`
	Authenticated    bool                       `json:"authenticated"`
	WorkspaceReady   bool                       `json:"workspaceReady"`
	WinFspReady      bool                       `json:"winFspReady"`
	DriveAvailable   bool                       `json:"driveAvailable"`
	ServerName       string                     `json:"serverName"`
	ServerVersion    string                     `json:"serverVersion"`
	ProtocolVersion  uint8                      `json:"protocolVersion"`
	TLSVersion       string                     `json:"tlsVersion"`
	LatencyMS        int64                      `json:"latencyMs"`
	Message          string                     `json:"message"`
	WorkspaceProfile *protocol.WorkspaceProfile `json:"workspaceProfile,omitempty"`
	Git              *protocol.GitHint          `json:"git,omitempty"`
	failure          *ConnectionFailure
}

type MountStatus struct {
	State         string                        `json:"state"`
	Workspace     WorkspaceConfig               `json:"workspace"`
	Route         *schedule.RouteQuality        `json:"route,omitempty"`
	Failure       *ConnectionFailure            `json:"failure,omitempty"`
	StartedAt     string                        `json:"startedAt,omitempty"`
	LastError     string                        `json:"lastError,omitempty"`
	WinFspReady   bool                          `json:"winFspReady"`
	Logs          []string                      `json:"logs,omitempty"`
	Writeback     []mountcore.WritebackSnapshot `json:"writeback,omitempty"`
	ProtocolRTTMS int64                         `json:"protocolRttMs,omitempty"`
}

type Preferences struct {
	LaunchAtLogin           bool     `json:"launchAtLogin"`
	MinimizeToTray          bool     `json:"minimizeToTray"`
	Notifications           bool     `json:"notifications"`
	AutoReconnect           bool     `json:"autoReconnect"`
	VerifyTLS               bool     `json:"verifyTLS"`
	WatchWorkspace          bool     `json:"watchWorkspace"`
	AuditLog                bool     `json:"auditLog"`
	ReadOnly                bool     `json:"readOnly"`
	NetworkVolume           bool     `json:"networkVolume"`
	RememberToken           bool     `json:"rememberToken"`
	ExtraIgnoreDirs         []string `json:"extraIgnoreDirs,omitempty"`
	WritebackBytesPerSecond int64    `json:"writebackBytesPerSecond,omitempty"`
}

type storedSettings struct {
	Preferences
	LastWorkspace WorkspaceConfig `json:"lastWorkspace,omitempty"`
}

type tokenStore interface {
	Put(string) error
	Get() (string, bool, error)
	Delete() error
}

type Manager struct {
	mu               sync.Mutex
	mountBinary      string
	cmd              *exec.Cmd
	stopPipe         io.WriteCloser
	done             chan struct{}
	state            string
	stopping         bool
	workspace        WorkspaceConfig
	startedAt        time.Time
	lastError        string
	failure          *ConnectionFailure
	attempt          uint64
	logs             []string
	sensitiveValues  []string
	preferences      Preferences
	preferencePath   string
	tunnel           *schedule.Endpoint
	checked          *scheduledCheck
	extraEnv         []string
	writebackDir     string
	lastWorkspace    WorkspaceConfig
	tokens           tokenStore
	statusPath       string
	protocolRTTMS    int64
	workspaceProfile *protocol.WorkspaceProfile
	remoteGit        *protocol.GitHint
}

// Only the next mount may skip a duplicate wizard check. Never retain the
// token, a live endpoint or a scheduler ticket for this purpose.
type scheduledCheck struct {
	key     [sha256.Size]byte
	expires time.Time
}

func checkKey(config WorkspaceConfig) ([sha256.Size]byte, bool) {
	// The wizard chooses these local options after checking the connection.
	config.Drive, config.ReadOnly = "", false
	data, err := json.Marshal(config)
	if err != nil {
		return [sha256.Size]byte{}, false
	}
	if config.TLS && config.TLSCA != "" {
		// Replacing the trust bundle at the same path changes the check.
		ca, err := os.ReadFile(config.TLSCA)
		if err != nil {
			return [sha256.Size]byte{}, false
		}
		data = append(data, ca...)
	}
	return sha256.Sum256(data), true
}

func (c *scheduledCheck) matches(config WorkspaceConfig) bool {
	if c == nil || !usesSchedule(config) || !time.Now().Before(c.expires) {
		return false
	}
	key, ok := checkKey(config)
	return ok && key == c.key
}

func NewManager(mountBinary string) *Manager {
	manager := &Manager{
		mountBinary: mountBinary,
		state:       "unmounted",
		preferences: defaultPreferences(),
	}
	manager.preferencePath = defaultPreferencePath()
	manager.tokens = wincred.New("DeveloperMount/workspace-token")
	manager.statusPath = climount.DefaultStatusPath()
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
	var stored storedSettings
	if json.Unmarshal(data, &stored) == nil {
		m.preferences = stored.Preferences
		m.lastWorkspace = stored.LastWorkspace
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
	if !preferences.RememberToken && m.tokens != nil {
		_ = m.tokens.Delete()
	}
	m.mu.Lock()
	last := m.lastWorkspace
	m.mu.Unlock()
	stored := storedSettings{Preferences: preferences, LastWorkspace: last}
	data, err := json.MarshalIndent(stored, "", "  ")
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
	m.mu.Lock()
	m.attempt++
	attempt := m.attempt
	m.checked = nil
	m.mu.Unlock()

	var passed *scheduledCheck
	result, err := checkLocal(config)
	if err == nil {
		var key [sha256.Size]byte
		var cacheable bool
		if usesSchedule(config) {
			key, cacheable = checkKey(config)
		}
		result, err = m.checkRemote(config, result)
		if err == nil && cacheable {
			passed = &scheduledCheck{key: key, expires: time.Now().Add(checkLifetime)}
		}
	}
	m.finishCheck(attempt, result.failure, passed)
	return result, err
}

func checkLocal(config WorkspaceConfig) (CheckResult, error) {
	result := CheckResult{
		WinFspReady:    lookupWinFsp() != "",
		DriveAvailable: lookupDriveFree(config.Drive),
	}
	if err := validateWorkspace(config); err != nil {
		return result.failed("local", "invalid_config", err)
	}
	if err := loadDrivePolicy().Check(config.Drive); err != nil {
		return result.failed("local", "drive_policy", err)
	}
	if !result.WinFspReady {
		return result.failed("local", "winfsp_missing", errors.New("未检测到 WinFsp，请先安装 WinFsp 2.x"))
	}
	if !result.DriveAvailable {
		return result.failed("local", "drive_busy", fmt.Errorf("盘符 %s: 已被占用", config.Drive))
	}
	return result, nil
}

func (m *Manager) checkRemote(config WorkspaceConfig, result CheckResult) (out CheckResult, checkErr error) {
	dialAddr, endpoint, err := m.openScheduledEndpoint(config)
	if err != nil {
		return result.failed("schedule", schedule.FailureReason(err), err)
	}
	if endpoint != nil {
		defer func() {
			// A TLS or authentication failure can follow successful routing.
			// Keep only its events, never the check's endpoint or credentials.
			if out.failure != nil {
				out.failure.History = endpoint.Quality().History
			}
			_ = endpoint.Close()
		}()
	}

	client := clientcore.New(dialAddr)
	client.DialTimeout = 5 * time.Second
	client.RequestTimeout = 5 * time.Second
	if config.TLS {
		tlsConfig, err := clientcore.LoadTLSConfig(config.TLSCA, tlsServerName(config), config.TLSInsecure)
		if err != nil {
			return result.failed("tls", "tls_config", err)
		}
		client.TLSConfig = tlsConfig
	}

	started := time.Now()
	if err := client.Connect(); err != nil {
		err = fmt.Errorf("连接服务器失败: %w", err)
		var op *net.OpError
		if config.TLS && !(errors.As(err, &op) && op.Op == "dial") {
			return result.failed("tls", "tls_failed", err)
		}
		return result.failed("connect", "server_unreachable", err)
	}
	result.ServerReachable = true
	defer client.Close()

	hello, err := client.Hello()
	if err != nil {
		return result.failed("protocol", "handshake_failed", fmt.Errorf("协议握手失败: %w", err))
	}
	result.ServerName = hello.ServerName
	result.ServerVersion = hello.ServerVersion
	result.ProtocolVersion = hello.SelectedProtocolVersion
	result.WorkspaceProfile = hello.WorkspaceProfile
	result.Git = hello.Git
	m.mu.Lock()
	m.workspaceProfile = hello.WorkspaceProfile
	m.remoteGit = hello.Git
	m.mu.Unlock()

	auth, err := client.Authenticate(config.Token)
	if err != nil {
		return result.failed("auth", "auth_failed", fmt.Errorf("身份验证失败: %w", err))
	}
	if !auth.Authenticated {
		return result.failed("auth", "auth_failed", errors.New("身份验证失败"))
	}
	result.Authenticated = auth.Authenticated
	instanceID := config.ClientInstanceID
	if instanceID == "" {
		instanceID = "developer-mount-ui-check"
	}
	if _, err := client.CreateSession(instanceID, 30); err != nil {
		return result.failed("session", "session_failed", fmt.Errorf("创建会话失败: %w", err))
	}
	if _, err := client.Heartbeat(); err != nil {
		return result.failed("session", "session_failed", fmt.Errorf("会话检查失败: %w", err))
	}
	if _, err := client.GetAttr(client.RootNodeID); err != nil {
		return result.failed("workspace", "workspace_unavailable", fmt.Errorf("工作区不可用: %w", err))
	}
	result.WorkspaceReady = true
	result.LatencyMS = maxInt64(1, time.Since(started).Milliseconds())
	if connection, ok := client.Conn.(*tls.Conn); ok {
		state := connection.ConnectionState()
		result.TLSVersion = tlsVersionName(state.Version)
	}
	result.OK = true
	result.Message = "连接、身份、WinFsp 与盘符检查均已通过"
	m.mu.Lock()
	m.protocolRTTMS = result.LatencyMS
	m.mu.Unlock()
	return result, nil
}

func (m *Manager) Mount(config WorkspaceConfig) (MountStatus, error) {
	config = normalizeWorkspace(config)
	m.mu.Lock()
	m.attempt++
	attempt := m.attempt
	checked := m.checked
	m.checked = nil
	busy := m.cmd != nil
	m.mu.Unlock()
	if busy {
		return m.Status(), errors.New("已有工作区正在挂载")
	}
	result, err := checkLocal(config)
	if err != nil {
		return m.mountFailure(attempt, result.failure, err)
	}
	if !checked.matches(config) {
		if result, err := m.checkRemote(config, result); err != nil {
			return m.mountFailure(attempt, result.failure, err)
		}
	}
	binary, err := m.resolveMountBinary()
	if err != nil {
		return m.mountFailure(attempt, newFailure("mount", "mount_missing"), err)
	}
	dialAddr, endpoint, err := m.openScheduledEndpoint(config)
	if err != nil {
		return m.mountFailure(attempt, newFailure("schedule", schedule.FailureReason(err)), err)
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
	config.NetworkVolume = m.preferences.NetworkVolume
	writebackDir := writebackDirFor(config)
	args := append(mountCommandArgs(config, dialAddr, writebackDir), extraMountFlags(m.preferences)...)
	command := exec.Command(binary, args...)
	command.Env = append(os.Environ(), "DEVMOUNT_AUTH_TOKEN="+config.Token, "DEVMOUNT_STOP_ON_STDIN_CLOSE=1")
	if len(m.extraEnv) > 0 {
		command.Env = append(command.Env, m.extraEnv...)
	}
	configureBackgroundCommand(command)
	stopPipe, err := command.StdinPipe()
	if err != nil {
		m.mu.Unlock()
		return m.mountFailure(attempt, newFailure("mount", "mount_start_failed"), fmt.Errorf("创建卸载通知管道: %w", err))
	}
	stdout, stdoutErr := command.StdoutPipe()
	stderr, stderrErr := command.StderrPipe()
	if stdoutErr != nil || stderrErr != nil {
		_ = stopPipe.Close()
		m.mu.Unlock()
		return m.mountFailure(attempt, newFailure("mount", "mount_start_failed"), errors.New("无法捕获挂载进程输出"))
	}
	m.attempt++
	m.checked = nil
	m.failure = nil
	m.state = "connecting"
	m.workspace = sanitizeWorkspace(config)
	m.startedAt = time.Now()
	m.lastError = ""
	m.logs = nil
	m.stopping = false
	m.writebackDir = writebackDir
	// Redact the longer value first if one credential contains the other.
	secrets := []string{config.Token, config.RelayCredential}
	if len(secrets[1]) > len(secrets[0]) {
		secrets[0], secrets[1] = secrets[1], secrets[0]
	}
	if err := command.Start(); err != nil {
		m.state = "error"
		m.failure = newFailure("mount", "mount_start_failed")
		m.lastError = redactSensitiveValues(err.Error(), secrets)
		m.mu.Unlock()
		return m.Status(), fmt.Errorf("启动挂载进程: %w", err)
	}
	m.sensitiveValues = secrets
	done := make(chan struct{})
	m.done = done
	m.cmd = command
	m.stopPipe = stopPipe
	m.tunnel = endpoint
	kept = true
	m.mu.Unlock()

	// Drain both pipes before Wait closes them. A late line still belongs to
	// this process and must be redacted using this mount's credentials.
	var output sync.WaitGroup
	output.Go(func() { m.captureOutput(stdout) })
	output.Go(func() { m.captureOutput(stderr) })
	go func() {
		output.Wait()
		m.waitForProcess(command, done)
	}()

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
				remember := m.preferences.RememberToken
				m.lastWorkspace = sanitizeWorkspace(config)
				m.mu.Unlock()
				if remember && m.tokens != nil && config.Token != "" {
					_ = m.tokens.Put(config.Token)
				}
				if !remember && m.tokens != nil {
					_ = m.tokens.Delete()
				}
				_ = m.writeStoredSettings()
				m.writeCLIStatus()
				return m.Status(), nil
			}
		case <-deadline.C:
			m.mu.Lock()
			if m.cmd == command && !m.stopping {
				m.failure = newFailure("mount", "mount_timeout")
			}
			m.mu.Unlock()
			_ = stopMountProcess(command, stopPipe, done)
			return m.Status(), fmt.Errorf("等待 %s: 挂载超时", config.Drive)
		}
	}
}

func (m *Manager) Unmount() (MountStatus, error) {
	m.mu.Lock()
	m.attempt++
	m.checked = nil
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
	m.writeCLIStatus()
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
	writebackDir := m.writebackDir
	status := MountStatus{
		State:       m.state,
		Workspace:   m.workspace,
		StartedAt:   formatTime(m.startedAt),
		LastError:   m.lastError,
		WinFspReady: lookupWinFsp() != "",
		Logs:        logs,
	}
	if m.failure != nil {
		failure := *m.failure
		failure.History = slices.Clone(failure.History)
		status.Failure = &failure
	}
	if m.tunnel != nil {
		quality := m.tunnel.Quality()
		status.Route = &quality
	}
	status.Writeback = mountcore.ReadWritebackStatus(writebackDir)
	status.ProtocolRTTMS = m.protocolRTTMS
	return status
}

func (m *Manager) writeStoredSettings() error {
	m.mu.Lock()
	preferences := m.preferences
	last := m.lastWorkspace
	path := m.preferencePath
	m.mu.Unlock()
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(storedSettings{Preferences: preferences, LastWorkspace: last}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}

func (m *Manager) writeCLIStatus() {
	m.writeCLIStatusFrom(m.Status())
}

func (m *Manager) writeCLIStatusFrom(status MountStatus) {
	path := m.statusPath
	if path == "" {
		return
	}
	file := climount.StatusFile{
		State:       status.State,
		Drive:       status.Workspace.Drive,
		Address:     status.Workspace.Address,
		Workspace:   status.Workspace.Workspace,
		LastError:   status.LastError,
		WinFspReady: status.WinFspReady,
	}
	if status.State == "unmounted" && status.LastError == "" {
		file.State = "idle"
	}
	if status.Failure != nil {
		file.FailureReason = status.Failure.Reason
		file.FailureStage = status.Failure.Stage
	}
	if m.cmd != nil && m.cmd.Process != nil {
		file.PID = m.cmd.Process.Pid
	}
	_ = climount.WriteStatus(path, file)
}

func (m *Manager) TryAutoMount() (MountStatus, error) {
	m.mu.Lock()
	remember := m.preferences.RememberToken
	last := m.lastWorkspace
	m.mu.Unlock()
	if !remember {
		return m.Status(), nil
	}
	if last.Address == "" {
		return m.Status(), nil
	}
	token := ""
	if m.tokens != nil {
		got, ok, err := m.tokens.Get()
		if err != nil {
			return m.mountFailure(0, newFailure("auth", "auth_failed"), err)
		}
		if ok {
			token = got
		}
	}
	if token == "" {
		return m.Status(), nil
	}
	last.Token = token
	return m.Mount(last)
}

func (m *Manager) LastWorkspace() WorkspaceConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastWorkspace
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
		m.attempt++
		m.sensitiveValues = nil
		if m.stopping && (err == nil || m.stopPipe == nil) {
			m.state = "unmounted"
			m.lastError = ""
			m.failure = nil
		} else {
			m.state = "error"
			if m.failure == nil {
				m.failure = newFailure("mount", mountExitReason(m.logs))
			}
			if endpoint != nil {
				m.failure.History = endpoint.Quality().History
			}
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

func (m *Manager) captureOutput(stream io.Reader) {
	reader := bufio.NewReaderSize(stream, bufio.MaxScanTokenSize)
	skipping := false
	for {
		b, partial, err := reader.ReadLine()
		if err != nil {
			return
		}
		// Keep draining an oversized line so the child cannot block on
		// a full pipe. Never log fragments that could split a credential.
		if partial || skipping {
			skipping = partial
			continue
		}
		line := strings.TrimSpace(string(b))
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
		policy := loadDrivePolicy()
		if policy.Forced != "" {
			config.Drive = policy.Forced
		} else if letters := policy.Letters(); len(letters) > 0 {
			config.Drive = letters[0]
		} else {
			config.Drive = defaultDrive
		}
	}
	return config
}

func (m *Manager) DrivePolicy() winpolicy.DrivePolicy {
	return loadDrivePolicy()
}

func (m *Manager) WorkspaceProfile() protocol.WorkspaceProfile {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.workspaceProfile != nil {
		return *m.workspaceProfile
	}
	return protocol.WorkspaceProfile{
		IgnoreDirs: []string{"node_modules", "dist", "build", "target", ".venv", "__pycache__"},
		HotDirs:    []string{".git", ".vscode", "src", "cmd", "internal"},
	}
}

func (m *Manager) RemoteGit() *protocol.GitHint {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.remoteGit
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

func writebackDirFor(config WorkspaceConfig) string {
	if config.ReadOnly {
		return ""
	}
	return mountcore.WritebackDirFor(config.Address, config.Workspace, config.Drive)
}

func extraMountFlags(prefs Preferences) []string {
	var args []string
	if len(prefs.ExtraIgnoreDirs) > 0 {
		args = append(args, "-extra-ignore", strings.Join(prefs.ExtraIgnoreDirs, ","))
	}
	if prefs.WritebackBytesPerSecond > 0 {
		args = append(args, "-writeback-bytes-per-second", strconv.FormatInt(prefs.WritebackBytesPerSecond, 10))
	}
	return args
}

func mountCommandArgs(config WorkspaceConfig, dialAddr, writebackDir string) []string {
	args := []string{
		"-addr", dialAddr,
		"-client-instance", "developer-mount-ui",
		"-op", "mount",
		"-mount-point", config.Drive + ":",
	}
	if config.ReadOnly {
		args = append(args, "-read-only")
	}
	if config.NetworkVolume {
		args = append(args, "-network-volume")
	}
	if writebackDir != "" {
		args = append(args, "-writeback-dir", writebackDir)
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

func mountExitReason(logs []string) string {
	for _, line := range logs {
		if strings.Contains(line, "remount_required") {
			return "remount_required"
		}
	}
	return "mount_exited"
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
