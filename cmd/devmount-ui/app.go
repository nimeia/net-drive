package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"developer-mount/internal/buildinfo"
	"developer-mount/internal/desktop"
	"developer-mount/internal/protocol"
	"developer-mount/internal/winpolicy"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

type BootstrapState struct {
	Version          string                    `json:"version"`
	Status           desktop.MountStatus       `json:"status"`
	Preferences      desktop.Preferences       `json:"preferences"`
	DrivePolicy      winpolicy.DrivePolicy     `json:"drivePolicy"`
	WorkspaceProfile protocol.WorkspaceProfile `json:"workspaceProfile"`
}

type DesktopApp struct {
	ctx     context.Context
	manager *desktop.Manager
}

func NewDesktopApp(mountBinary string) *DesktopApp {
	manager := desktop.NewManager(mountBinary)
	_ = manager.ReconcileLaunchAtLogin()
	return &DesktopApp{manager: manager}
}

func (a *DesktopApp) Startup(ctx context.Context) {
	a.ctx = ctx
	if a.manager.Preferences().RememberToken {
		_, _ = a.manager.TryAutoMount()
	}
}

func (a *DesktopApp) Shutdown(context.Context) {
	a.manager.Shutdown()
}

func (a *DesktopApp) Bootstrap() BootstrapState {
	return BootstrapState{
		Version:          buildinfo.Version,
		Status:           a.manager.Status(),
		Preferences:      a.manager.Preferences(),
		DrivePolicy:      a.manager.DrivePolicy(),
		WorkspaceProfile: a.manager.WorkspaceProfile(),
	}
}

func (a *DesktopApp) WorkspaceProfile() protocol.WorkspaceProfile {
	return a.manager.WorkspaceProfile()
}

func (a *DesktopApp) DrivePolicy() winpolicy.DrivePolicy {
	return a.manager.DrivePolicy()
}

func (a *DesktopApp) CheckWorkspace(config desktop.WorkspaceConfig) (desktop.CheckResult, error) {
	return a.manager.Check(config)
}

func (a *DesktopApp) MountWorkspace(config desktop.WorkspaceConfig) (desktop.MountStatus, error) {
	return a.manager.Mount(config)
}

func (a *DesktopApp) UnmountWorkspace() (desktop.MountStatus, error) {
	return a.manager.Unmount()
}

func (a *DesktopApp) OpenWorkspace() error {
	return a.manager.OpenWorkspace()
}

func (a *DesktopApp) OpenWinFspWebsite() {
	if a.ctx != nil {
		wailsruntime.BrowserOpenURL(a.ctx, "https://winfsp.dev/rel/")
	}
}

func (a *DesktopApp) OpenPrivacyPolicy() {
	if a.ctx != nil {
		wailsruntime.BrowserOpenURL(
			a.ctx,
			"https://github.com/nimeia/net-drive/blob/main/docs/store/privacy-policy.zh-CN.md",
		)
	}
}

func (a *DesktopApp) OpenSupportWebsite() {
	if a.ctx != nil {
		wailsruntime.BrowserOpenURL(a.ctx, "https://github.com/nimeia/net-drive/issues")
	}
}

func (a *DesktopApp) Status() desktop.MountStatus {
	return a.manager.Status()
}

func (a *DesktopApp) Diagnostics() desktop.Diagnostics {
	return a.manager.Diagnostics()
}

func (a *DesktopApp) SavePreferences(preferences desktop.Preferences) error {
	return a.manager.SavePreferences(preferences)
}

func (a *DesktopApp) ExportDiagnostics() (string, error) {
	if a.ctx == nil {
		return "", fmt.Errorf("窗口尚未就绪")
	}
	path, err := wailsruntime.SaveFileDialog(a.ctx, wailsruntime.SaveDialogOptions{
		Title:           "导出 Developer Mount 诊断信息",
		DefaultFilename: fmt.Sprintf("developer-mount-diagnostics-%s.json", time.Now().Format("20060102-150405")),
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "JSON 文件", Pattern: "*.json"},
		},
	})
	if err != nil || path == "" {
		return path, err
	}
	data, err := json.MarshalIndent(a.manager.Diagnostics(), "", "  ")
	if err != nil {
		return "", fmt.Errorf("生成诊断信息: %w", err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		return "", fmt.Errorf("写入诊断文件: %w", err)
	}
	return filepath.Clean(path), nil
}

func (a *DesktopApp) WindowMinimise() {
	if a.ctx != nil {
		wailsruntime.WindowMinimise(a.ctx)
	}
}

func (a *DesktopApp) WindowToggleMaximise() {
	if a.ctx != nil {
		wailsruntime.WindowToggleMaximise(a.ctx)
	}
}

func (a *DesktopApp) WindowClose() {
	if a.ctx != nil {
		wailsruntime.Quit(a.ctx)
	}
}

func (a *DesktopApp) ShowWindow() {
	if a.ctx != nil {
		wailsruntime.WindowShow(a.ctx)
		wailsruntime.WindowUnminimise(a.ctx)
	}
}
