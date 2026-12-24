function backend() {
  return window.go?.main?.DesktopApp ?? null;
}

const APP_VERSION = import.meta.env.VITE_APP_VERSION || "0.9.0";

export function isDesktopHost() {
  return backend() !== null;
}

export async function bootstrap() {
  return backend()?.Bootstrap?.() ?? null;
}

export async function drivePolicy() {
  const hosted = backend();
  if (hosted?.DrivePolicy) {
    return hosted.DrivePolicy();
  }
  return { allowed: ["V", "M", "R", "W"], forced: "" };
}

export async function workspaceProfile() {
  const hosted = backend();
  if (hosted?.WorkspaceProfile) {
    return hosted.WorkspaceProfile();
  }
  return {
    ignore_dirs: ["node_modules", "dist", "build", "target", ".venv", "__pycache__"],
    hot_dirs: [".git", ".vscode", "src", "cmd", "internal"],
  };
}

export async function checkWorkspace(config) {
  const target = backend();
  if (!target) {
    await delay(1500);
    return {
      ok: true,
      serverReachable: true,
      authenticated: true,
      workspaceReady: true,
      winFspReady: true,
      driveAvailable: true,
      serverName: "devmount",
      serverVersion: APP_VERSION,
      protocolVersion: 1,
      tlsVersion: config.tls ? "TLS 1.3" : "",
      latencyMs: 24,
      message: "预览环境检查通过",
    };
  }
  return target.CheckWorkspace(config);
}

export async function mountWorkspace(config) {
  const target = backend();
  if (!target) {
    await delay(1100);
    return {
      state: "mounted",
      workspace: { ...config, token: "", relayCredential: "" },
      winFspReady: true,
      logs: [],
    };
  }
  return target.MountWorkspace(config);
}

export async function unmountWorkspace() {
  const target = backend();
  if (!target) {
    await delay(280);
    return { state: "unmounted", workspace: {}, winFspReady: true, logs: [] };
  }
  return target.UnmountWorkspace();
}

export async function openWorkspace() {
  return backend()?.OpenWorkspace?.() ?? null;
}

export function openWinFspWebsite() {
  const target = backend();
  if (target?.OpenWinFspWebsite) {
    target.OpenWinFspWebsite();
    return;
  }
  window.open("https://winfsp.dev/rel/", "_blank", "noopener,noreferrer");
}

export function openPrivacyPolicy() {
  const target = backend();
  if (target?.OpenPrivacyPolicy) {
    target.OpenPrivacyPolicy();
    return;
  }
  window.open(
    "https://github.com/nimeia/net-drive/blob/main/docs/store/privacy-policy.zh-CN.md",
    "_blank",
    "noopener,noreferrer",
  );
}

export function openSupportWebsite() {
  const target = backend();
  if (target?.OpenSupportWebsite) {
    target.OpenSupportWebsite();
    return;
  }
  window.open(
    "https://github.com/nimeia/net-drive/issues",
    "_blank",
    "noopener,noreferrer",
  );
}

export async function status() {
  return backend()?.Status?.() ?? null;
}

export async function diagnostics() {
  return backend()?.Diagnostics?.() ?? null;
}

export async function savePreferences(preferences) {
  return backend()?.SavePreferences?.(preferences) ?? null;
}

export async function exportDiagnostics() {
  return backend()?.ExportDiagnostics?.() ?? null;
}

export function minimiseWindow() {
  backend()?.WindowMinimise?.();
}

export function toggleMaximiseWindow() {
  backend()?.WindowToggleMaximise?.();
}

export function closeWindow() {
  backend()?.WindowClose?.();
}

export function errorMessage(error) {
  if (typeof error === "string") return error;
  if (error?.message) return error.message;
  return "操作未完成，请检查连接与运行环境";
}

function delay(duration) {
  return new Promise((resolve) => window.setTimeout(resolve, duration));
}
