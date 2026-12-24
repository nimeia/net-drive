const names = { tcp: "TCP 直连", udp: "UDP 直连", relay: "中继" };
const issues = {
  direct_unavailable: ["直连未建立", "请检查两端的网络连接。中继可用时会自动接替直连。"],
  direct_disconnected: ["直连中断", "正在等待新连接。若频繁中断，请检查两端的网络稳定性。"],
  relay_disconnected: ["中继中断", "请确认调度服务与工作区仍在线。"],
  udp_retransmits: ["UDP 上行重传较多", "当前传输会继续，冷却期间的新连接优先使用中继。"],
  scheduler_unreachable: ["无法连接调度服务", "请核对调度地址和端口，确认调度服务正在运行。"],
  workspace_offline: ["工作区离线", "请确认工作区服务已启动，并使用正确的工作区 ID 注册。"],
  relay_capacity: ["中继名额已满", "请稍后重试，或联系管理员检查中继并发限制。"],
  workspace_unavailable: ["工作区不可用", "请确认文件服务已启动，且当前账户可以访问工作区。"],
  setup_timeout: ["连接超时", "请检查网络延迟和服务端负载，稍后重试。"],
  setup_failed: ["路径协商失败", "请核对调度地址、工作区 ID 与两端的连接设置。"],
  canceled: ["连接已取消", "需要时可以重新连接工作区。"],
  server_unreachable: ["无法连接文件服务", "请核对服务器地址和端口，确认文件服务正在运行。"],
  invalid_config: ["连接设置不完整", "请重新打开连接向导，核对地址和必填项。"],
  winfsp_missing: ["未检测到 WinFsp", "请安装 WinFsp 2.x，再重新打开 Developer Mount。"],
  drive_busy: ["盘符已占用", "请在连接向导中选择其他可用盘符。"],
  drive_policy: ["盘符被策略限制", "当前设备只允许使用管理员指定的盘符。请改选允许的盘符，或联系管理员。"],
  tls_config: ["TLS 配置不可用", "请核对 CA 证书路径和服务器名称。"],
  tls_failed: ["TLS 握手失败", "请核对服务器名称、证书有效期和签发机构。"],
  handshake_failed: ["协议握手失败", "请确认连接的是文件服务端口，并检查两端的协议版本。"],
  auth_failed: ["身份验证失败", "请在连接向导中更新认证令牌，确认账户仍有访问权限。"],
  session_failed: ["会话建立失败", "请检查文件服务的运行状态，稍后重新连接。"],
  mount_missing: ["未找到挂载程序", "请检查 Developer Mount 安装是否完整。"],
  mount_start_failed: ["挂载程序无法启动", "请检查本机安装与运行权限。"],
  mount_timeout: ["等待挂载超时", "请检查 WinFsp 运行状态和可用盘符，再重新挂载。"],
  mount_exited: ["挂载程序已退出", "请确认文件服务和 WinFsp 可用，再重新挂载。"],
  remount_required: ["需要重新挂载", "断线时间过长，卷已卸载。请重新连接工作区。"],
};

const stages = { local: "本机检查", schedule: "调度", connect: "连接", tls: "TLS", protocol: "协议", auth: "认证", session: "会话", workspace: "工作区", mount: "挂载" };

function issue(code) {
  return Object.hasOwn(issues, code) ? issues[code] : ["连接未完成", "请检查连接配置和服务状态后重试。"];
}

export function clockTime(at) {
  const date = new Date(at);
  return Number.isFinite(date.getTime()) ? date.toLocaleTimeString("zh-CN", { hour12: false }) : "--";
}

export function failureView(failure) {
  const stage = Object.hasOwn(stages, failure?.stage) ? stages[failure.stage] : "连接";
  const known = Object.hasOwn(issues, failure?.reason);
  const [title, detail] = issue(failure?.reason);
  return { stage, title, detail, code: known ? failure.reason : "unknown", events: routeHistory(failure?.history) };
}

function routeEvent(event) {
  const via = Object.hasOwn(names, event.via) ? names[event.via] : "连接";
  const from = Object.hasOwn(names, event.from) ? names[event.from] : "原路径";
  const [reason, hint] = issue(event.reason);
  const setup = event.setupMs > 0 ? `建连 ${event.setupMs} ms` : "建连 <1 ms";
  let title, detail;
  switch (event.kind) {
    case "selected":
      title = `已接入${via}`;
      detail = event.reason ? `${reason} · ${setup}` : setup;
      break;
    case "switched":
      title = `${from} → ${via}`;
      detail = event.reason ? `${reason} · ${setup}` : setup;
      break;
    case "disconnected":
      title = `${via}中断`;
      detail = hint;
      break;
    case "failed":
      title = reason;
      detail = hint;
      break;
    case "degraded":
      title = reason;
      detail = hint;
      break;
    default: return null;
  }
  return { id: [event.at, event.kind, title].join("/"), time: clockTime(event.at), kind: event.kind, title, detail };
}

function routeHistory(history) {
  return (history ?? []).map(routeEvent).filter(Boolean).reverse();
}

function bytes(value) {
  if (!Number.isFinite(value) || value < 0) return "--";
  if (value < 1024) return `${value} B`;
  const units = ["KiB", "MiB", "GiB", "TiB"];
  let size = value / 1024;
  let index = 0;
  while (size >= 1024 && index < units.length - 1) {
    size /= 1024;
    index++;
  }
  return `${size.toFixed(1)} ${units[index]}`;
}

// Setup covers the complete route negotiation. Only a live UDP stream
// has measured packet round trips, which are distinct from setup time.
export function routeView(route) {
  if (!route || !Object.hasOwn(names, route.via)) return null;
  const name = names[route.via];
  const waiting = route.active === 0;
  const udp = !waiting && route.via === "udp" ? route.udp : null;
  const rtt = udp?.rttMs > 0 ? `${udp.rttMs} ms` : "--";
  const setup = route.setupMs === 0 ? "<1 ms" : `${route.setupMs} ms`;
  const reason = route.reason ? issue(route.reason)[0] : null;
  const rows = [
    [waiting ? "上次路径" : "当前路径", name],
    ["活动连接", route.active],
    ["建连用时", setup],
    ["累计上传", bytes(route.uploadBytes)],
    ["累计下载", bytes(route.downloadBytes)],
  ];
  if (udp) {
    rows.push(
      ["UDP 往返", rtt],
      ["发送窗口", `${udp.window} 包`],
      ["重传超时", `${udp.rtoMs} ms`],
      ["上行首发 / 重传", `${udp.sentPackets} / ${udp.retransmits} 包`],
    );
  }
  rows.push(["切换 / 直连失败", `${route.switches} / ${route.directFailures} 次`]);
  if (route.retryAfterMs > 0) {
    if (reason) rows.push(["中继优先原因", reason]);
    rows.push(["直连冷却剩余", `${Math.ceil(route.retryAfterMs / 1000)} 秒`]);
  }
  return {
    name, waiting, rows, reason, active: route.active,
    events: routeHistory(route.history),
    upload: waiting ? "--" : bytes(route.uploadBytesPerSec),
    download: waiting ? "--" : bytes(route.downloadBytesPerSec),
    uploaded: bytes(route.uploadBytes),
    downloaded: bytes(route.downloadBytes),
    highLatency: udp?.rttMs >= 200,
    degraded: !!udp && route.reason === "udp_retransmits",
    metric: udp ? "往返" : "建连",
    value: waiting ? "--" : udp ? rtt : setup,
  };
}

// History is newest first. Match the last observed event so a quick
// failover and recovery between two UI polls both reach the activity feed.
export function newRouteEvents(previous, current) {
  if (!previous || !current) return [];
  const last = previous.events[0]?.id;
  const index = current.events.findIndex((event) => event.id === last);
  return index < 0 ? current.events : current.events.slice(0, index);
}

function writebackEvent(entry) {
  const path = entry.path || "/";
  const now = clockTime(new Date().toISOString());
  switch (entry.state) {
    case "failed":
      return { id: `wb-${path}-failed`, kind: "failed", title: "上传失败", detail: `${path} · ${entry.error || "远端写入失败"}`, time: now };
    case "conflict":
      return { id: `wb-${path}-conflict`, kind: "conflict", title: "上传冲突", detail: `${path} · 远端文件已变更，未覆盖`, time: now };
    case "pending":
    case "uploading":
    case "dirty":
      return { id: `wb-${path}-pending`, kind: "pending", title: "文件待上传", detail: `${path} · ${entry.size ?? 0} 字节`, time: now };
    default:
      return null;
  }
}

export function newWritebackEvents(previous, current) {
  const prev = new Map((previous ?? []).map((entry) => [entry.path, entry]));
  const next = current ?? [];
  const events = [];
  const seen = new Set();
  for (const entry of next) {
    seen.add(entry.path);
    const before = prev.get(entry.path);
    if (before && before.state === entry.state && (before.error ?? "") === (entry.error ?? "")) {
      continue;
    }
    const event = writebackEvent(entry);
    if (event) events.push(event);
  }
  for (const [path, before] of prev) {
    if (seen.has(path)) continue;
    if (["pending", "uploading", "failed"].includes(before.state)) {
      events.push({
        id: `wb-${path}-uploaded`,
        kind: "uploaded",
        title: "已上传到远端",
        detail: path,
        time: clockTime(new Date().toISOString()),
      });
    }
  }
  return events;
}

export function writebackSummary(entries) {
  const list = entries ?? [];
  let pending = 0;
  let failed = 0;
  let conflict = 0;
  for (const entry of list) {
    if (entry.state === "failed") failed += 1;
    else if (entry.state === "conflict") conflict += 1;
    else if (entry.state === "pending" || entry.state === "uploading" || entry.state === "dirty") pending += 1;
  }
  if (!pending && !failed && !conflict) return "";
  const parts = [];
  if (pending) parts.push(`待上传 ${pending}`);
  if (failed) parts.push(`失败 ${failed}`);
  if (conflict) parts.push(`冲突 ${conflict}`);
  return parts.join(" · ");
}

export function diagnosis(state, winFspReady, route, failure) {
  if (!winFspReady || failure || state === "error") {
    const { title, detail } = failureView(winFspReady ? failure : { reason: "winfsp_missing" });
    return { title, detail, tone: "error", label: "需要处理" };
  }
  if (route?.waiting || state === "reconnecting" || state === "connecting") {
    const recent = route?.events[0];
    const interrupted = ["failed", "disconnected"].includes(recent?.kind);
    return {
      title: interrupted ? recent.title : route?.waiting ? "等待重连" : "连接状态更新中",
      detail: interrupted ? recent.detail : "连接恢复后会自动更新路径与传输数据。",
      tone: "pending", label: route?.waiting ? "等待重连" : "处理中",
    };
  }
  if (state !== "mounted") {
    return { title: "工作区尚未挂载", detail: "连接工作区后可以查看挂载状态。", tone: "pending", label: "待连接" };
  }
  const latest = route?.events[0];
  if (latest?.kind === "failed") {
    return { title: `最近一次建连失败 · ${latest.title}`, detail: latest.detail, tone: "pending", label: `${route.active} 条连接仍可用` };
  }
  if (route?.degraded) {
    const [title, detail] = issue("udp_retransmits");
    return { title, detail, tone: "pending", label: "网络波动" };
  }
  if (route?.highLatency) {
    return { title: "UDP 往返延迟偏高", detail: `当前往返时间为 ${route.value}，频繁读写小文件时可能会有延迟。`, tone: "pending", label: "≥ 200 ms" };
  }
  return {
    title: route ? `${route.name}已连接` : "工作区已挂载",
    detail: route ? `当前有 ${route.active} 条活动连接，速率统计包含所有连接。` : "当前挂载未使用调度服务，无法显示路径与传输统计。",
    label: "已连接", tone: "success",
  };
}
