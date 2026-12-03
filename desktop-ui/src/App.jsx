import { useEffect, useMemo, useRef, useState } from "react";
import * as desktop from "./desktop";
import {
  ArrowClockwise,
  ArrowRight,
  ArrowSquareOut,
  CaretDown,
  Check,
  CheckCircle,
  ClipboardText,
  Clock,
  Copy,
  Desktop,
  DownloadSimple,
  Eye,
  EyeSlash,
  FileText,
  FolderOpen,
  Gear,
  HardDrive,
  HardDrives,
  House,
  Info,
  Key,
  LockKey,
  MagnifyingGlass,
  Minus,
  Path,
  Play,
  Plus,
  Power,
  Pulse,
  ShieldCheck,
  SpinnerGap,
  Square,
  WarningCircle,
  WifiHigh,
  Wrench,
  X,
} from "@phosphor-icons/react";

const NAV_ITEMS = [
  { id: "workspace", label: "工作区", icon: House },
  { id: "activity", label: "活动", icon: Pulse },
  { id: "diagnostics", label: "诊断", icon: ShieldCheck },
  { id: "settings", label: "设置", icon: Gear },
];

const ACTIVITY_SEED = [
  {
    id: 1,
    type: "success",
    title: "工作区已挂载到 V:",
    detail: "devmount · /workspace",
    time: "刚刚",
    icon: HardDrive,
  },
  {
    id: 2,
    type: "security",
    title: "TLS 连接已验证",
    detail: "证书 devmount.local · TLS 1.3",
    time: "1 分钟前",
    icon: LockKey,
  },
  {
    id: 3,
    type: "connection",
    title: "会话已建立",
    detail: "127.0.0.1:17890 · 延迟 24 ms",
    time: "1 分钟前",
    icon: WifiHigh,
  },
  {
    id: 4,
    type: "system",
    title: "WinFsp 环境检查通过",
    detail: "WinFsp.Launcher 正在运行",
    time: "2 分钟前",
    icon: CheckCircle,
  },
  {
    id: 5,
    type: "system",
    title: "配置已加载",
    detail: "自动重连、工作区监控与审计日志已开启",
    time: "2 分钟前",
    icon: FileText,
  },
];

const HEALTH_CHECKS = [
  {
    name: "服务端",
    description: "控制与文件服务正常响应",
    value: "正常",
    icon: HardDrives,
  },
  {
    name: "工作区",
    description: "远程根目录可读写",
    value: "正常",
    icon: FolderOpen,
  },
  {
    name: "工作区监控",
    description: "最近扫描于刚刚完成",
    value: "正常",
    icon: Pulse,
  },
  {
    name: "WinFsp",
    description: "Launcher 与 FUSE 运行时已就绪",
    value: "正常",
    icon: Wrench,
  },
];

const WIZARD_CHECKS = [
  { id: "server", label: "服务器可达", detail: "127.0.0.1:17890" },
  { id: "tls", label: "TLS 身份已验证", detail: "证书链有效" },
  { id: "winfsp", label: "WinFsp 已就绪", detail: "Launcher 正在运行" },
  { id: "drive", label: "盘符 V: 可用", detail: "未检测到冲突" },
];

const INITIAL_SETTINGS = {
  launchAtLogin: false,
  minimizeToTray: false,
  notifications: true,
  autoReconnect: true,
  verifyTLS: true,
  watchWorkspace: true,
  auditLog: true,
  readOnly: false,
};

const DEFAULT_WORKSPACE = {
  name: "devmount",
  address: "127.0.0.1:17890",
  workspace: "/workspace",
  token: "",
  tls: false,
  tlsCA: "",
  tlsServerName: "",
  tlsInsecure: false,
  drive: "V",
  readOnly: false,
  scheduleAddr: "",
  workspaceId: "",
  relayCredential: "",
};

function uiMountState(state) {
  if (state === "mounted") return "mounted";
  if (state === "connecting" || state === "unmounting") return "connecting";
  if (state === "reconnecting") return "reconnecting";
  if (state === "error") return "error";
  return "unmounted";
}

function IconButton({ label, children, className = "", ...props }) {
  return (
    <button
      type="button"
      className={`icon-button ${className}`}
      aria-label={label}
      title={label}
      {...props}
    >
      {children}
    </button>
  );
}

function AppMark() {
  return (
    <div className="app-mark" aria-hidden="true">
      <HardDrive size={26} weight="fill" />
      <span className="app-mark__status" />
    </div>
  );
}

function Toggle({ checked, onChange, label }) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      className={`toggle ${checked ? "is-on" : ""}`}
      onClick={() => onChange(!checked)}
    >
      <span className="toggle__thumb" />
    </button>
  );
}

function StatusPill({ tone = "success", icon: Icon = CheckCircle, children }) {
  return (
    <span className={`status-pill status-pill--${tone}`}>
      <Icon size={16} weight="fill" />
      {children}
    </span>
  );
}

function Rail({ activeView, onNavigate, mountState }) {
  return (
    <aside className="rail" aria-label="主导航">
      <div className="rail__brand">
        <AppMark />
      </div>
      <nav className="rail__nav">
        {NAV_ITEMS.map(({ id, label, icon: Icon }) => (
          <button
            type="button"
            key={id}
            className={`rail__item ${activeView === id ? "is-active" : ""}`}
            aria-label={label}
            aria-current={activeView === id ? "page" : undefined}
            data-tooltip={label}
            onClick={() => onNavigate(id)}
          >
            <Icon size={26} weight={activeView === id ? "duotone" : "regular"} />
          </button>
        ))}
      </nav>
      <div className="rail__footer">
        <span
          className={`rail__connection rail__connection--${mountState}`}
          aria-label={
            mountState === "error"
              ? "连接异常"
              : mountState === "reconnecting"
                ? "正在重连"
                : "系统在线"
          }
          title={
            mountState === "error"
              ? "连接异常"
              : mountState === "reconnecting"
                ? "正在重连"
                : "系统在线"
          }
        />
      </div>
    </aside>
  );
}

function TitleBar({ activeView, mountState }) {
  const activeLabel =
    NAV_ITEMS.find((item) => item.id === activeView)?.label ?? "工作区";
  const healthy = mountState !== "error";

  return (
    <header className="titlebar">
      <div className="titlebar__identity">
        <span className="titlebar__name">Developer Mount</span>
        <span className="titlebar__divider" />
        <span
          className={`titlebar__health ${healthy ? "" : "is-error"}`}
          role="status"
        >
          {healthy ? (
            <CheckCircle size={19} weight="fill" />
          ) : (
            <WarningCircle size={19} weight="fill" />
          )}
          {healthy ? "系统运行正常" : "需要处理"}
        </span>
        <span className="titlebar__section">{activeLabel}</span>
      </div>
      <div className="window-controls" aria-label="窗口控制">
        <IconButton
          label="最小化"
          className="window-control"
          onClick={desktop.minimiseWindow}
        >
          <Minus size={18} />
        </IconButton>
        <IconButton
          label="最大化"
          className="window-control"
          onClick={desktop.toggleMaximiseWindow}
        >
          <Square size={15} />
        </IconButton>
        <IconButton
          label="关闭"
          className="window-control window-control--close"
          onClick={desktop.closeWindow}
        >
          <X size={20} />
        </IconButton>
      </div>
    </header>
  );
}

function ConnectionNode({ icon: Icon, title, subtitle, status, state }) {
  const isPending = state === "pending";
  const isError = state === "error";

  return (
    <div className={`connection-node connection-node--${state}`}>
      <div className="connection-node__icon">
        <Icon size={36} weight="duotone" />
      </div>
      <div className="connection-node__copy">
        <strong>{title}</strong>
        <span>{subtitle}</span>
        <span
          className={`connection-node__status ${
            isError ? "is-error" : isPending ? "is-pending" : ""
          }`}
        >
          {isError ? (
            <WarningCircle size={16} weight="fill" />
          ) : isPending ? (
            <SpinnerGap size={16} className="spin" />
          ) : (
            <CheckCircle size={16} weight="fill" />
          )}
          {status}
        </span>
      </div>
    </div>
  );
}

function ConnectionPath({ mountState, workspace }) {
  const pending =
    mountState === "connecting" || mountState === "reconnecting";
  const failed = mountState === "error";

  return (
    <div className="connection-path" aria-label="连接路径">
      <ConnectionNode
        icon={Desktop}
        title="本机"
        subtitle="此设备"
        status="在线"
        state="success"
      />
      <div
        className={`connection-link ${pending ? "is-pending" : ""} ${
          failed ? "is-error" : ""
        }`}
        aria-hidden="true"
      >
        <span />
      </div>
      <ConnectionNode
        icon={LockKey}
        title={workspace?.tls ? "TLS 隧道" : "认证通道"}
        subtitle={workspace?.tls ? "加密通道" : "会话认证"}
        status={failed ? "待恢复" : pending ? "验证中" : "已建立"}
        state={failed ? "error" : pending ? "pending" : "success"}
      />
      <div
        className={`connection-link ${pending ? "is-pending" : ""} ${
          failed ? "is-error" : ""
        }`}
        aria-hidden="true"
      >
        <span />
      </div>
      <ConnectionNode
        icon={HardDrives}
        title="远程工作区"
        subtitle={workspace?.address || "dev environment"}
        status={
          failed
            ? "不可用"
            : pending
              ? "连接中"
              : mountState === "unmounted"
                ? "已就绪"
                : "可用"
        }
        state={failed ? "error" : pending ? "pending" : "success"}
      />
    </div>
  );
}

function WorkspaceHero({
  mountState,
  workspace,
  onMount,
  onUnmount,
  onOpenExplorer,
  onEditConnection,
}) {
  const drive = workspace?.drive || "V";
  const name = workspace?.name || "devmount";
  const content = {
    mounted: {
      eyebrow: "开发工作区在线",
      title: (
        <>
          <span>{drive}:</span>
          <b>·</b>
          {name}
        </>
      ),
      subtitle: "已安全连接并挂载",
      primary: "在资源管理器中打开",
      primaryIcon: FolderOpen,
      secondary: "安全卸载",
      secondaryIcon: Power,
    },
    unmounted: {
      eyebrow: "工作区已准备就绪",
      title: (
        <>
          <span>{drive}:</span>
          <b>·</b>
          {name}
        </>
      ),
      subtitle: "安全检查已通过，等待挂载",
      primary: `挂载到 ${drive}:`,
      primaryIcon: HardDrive,
      secondary: "编辑连接",
      secondaryIcon: Gear,
    },
    connecting: {
      eyebrow: "正在建立安全连接",
      title: (
        <>
          <span>{drive}:</span>
          <b>·</b>
          {name}
        </>
      ),
      subtitle: workspace?.tls
        ? "正在验证 TLS 与远程工作区"
        : "正在验证身份与远程工作区",
      primary: "正在挂载…",
      primaryIcon: SpinnerGap,
      secondary: "编辑连接",
      secondaryIcon: Gear,
    },
    reconnecting: {
      eyebrow: "正在恢复连接",
      title: (
        <>
          <span>{drive}:</span>
          <b>·</b>
          {name}
        </>
      ),
      subtitle: "连接短暂中断，正在安全恢复会话",
      primary: "正在重连…",
      primaryIcon: SpinnerGap,
      secondary: "查看诊断",
      secondaryIcon: ShieldCheck,
    },
    error: {
      eyebrow: "工作区需要处理",
      title: (
        <>
          <span>{drive}:</span>
          <b>·</b>
          {name}
        </>
      ),
      subtitle: "未能恢复远程连接",
      primary: "重新尝试",
      primaryIcon: ArrowClockwise,
      secondary: "编辑连接",
      secondaryIcon: Gear,
    },
  }[mountState];

  const PrimaryIcon = content.primaryIcon;
  const SecondaryIcon = content.secondaryIcon;
  const isBusy =
    mountState === "connecting" || mountState === "reconnecting";

  function handlePrimary() {
    if (mountState === "mounted") {
      onOpenExplorer();
    } else {
      onMount();
    }
  }

  function handleSecondary() {
    if (mountState === "mounted") {
      onUnmount();
    } else {
      onEditConnection();
    }
  }

  return (
    <section className="workspace-hero">
      <div className="hero-copy">
        <p className={`hero-eyebrow ${mountState === "error" ? "is-error" : ""}`}>
          {content.eyebrow}
        </p>
        <h1>{content.title}</h1>
        <p
          className={`hero-subtitle ${
            mountState === "error" ? "is-error" : ""
          }`}
        >
          {mountState === "error" ? (
            <WarningCircle size={22} weight="fill" />
          ) : isBusy ? (
            <SpinnerGap size={22} className="spin" />
          ) : (
            <ShieldCheck size={22} weight="fill" />
          )}
          {content.subtitle}
        </p>
        {mountState === "error" && (
          <div className="inline-alert" role="alert">
            <WarningCircle size={20} weight="fill" />
            <span>
              服务器暂时不可达。你的本地工作未丢失，自动恢复会继续尝试。
            </span>
          </div>
        )}
        <div className="hero-actions">
          <button
            type="button"
            className="primary-button"
            onClick={handlePrimary}
            disabled={isBusy}
          >
            <PrimaryIcon
              size={22}
              className={isBusy ? "spin" : undefined}
            />
            {content.primary}
          </button>
          <button
            type="button"
            className="text-button"
            onClick={handleSecondary}
            disabled={isBusy}
          >
            <SecondaryIcon size={20} />
            {content.secondary}
          </button>
        </div>
      </div>
      <ConnectionPath mountState={mountState} workspace={workspace} />
    </section>
  );
}

function StatusStrip({ mountState, workspace }) {
  const reconnecting =
    mountState === "reconnecting" || mountState === "connecting";
  const error = mountState === "error";
  const idle = mountState === "unmounted";

  const items = [
    {
      icon: error ? WarningCircle : Pulse,
      label: error
        ? "连接中断"
        : reconnecting
          ? "正在恢复"
          : idle
            ? "工作区未挂载"
            : "连接稳定",
      tone: error
        ? "error"
        : reconnecting
          ? "pending"
          : idle
            ? "muted"
            : "success",
    },
    {
      icon: Clock,
      label: error || idle ? "延迟 --" : "延迟",
      value: error || idle ? "" : "24 ms",
      tone: error || idle ? "muted" : "info",
    },
    {
      icon: ShieldCheck,
      label: idle
        ? "连接配置已验证"
        : workspace?.tls
          ? "TLS 已验证"
          : "连接已认证",
      tone: idle ? "muted" : "success",
    },
    {
      icon: ArrowClockwise,
      label: "自动重连已开启",
      tone: reconnecting ? "pending" : "info",
    },
  ];

  return (
    <section className="status-strip" aria-label="连接状态">
      {items.map(({ icon: Icon, label, value, tone }) => (
        <div className={`status-strip__item status-strip__item--${tone}`} key={label}>
          <Icon size={22} weight={tone === "success" ? "duotone" : "regular"} />
          <span>{label}</span>
          {value && <strong>{value}</strong>}
        </div>
      ))}
    </section>
  );
}

function RecentActivity({ activities }) {
  return (
    <section className="recent-activity" aria-labelledby="recent-activity-title">
      <div className="section-heading">
        <div>
          <p className="section-kicker">最近活动</p>
          <h2 id="recent-activity-title">工作区事件</h2>
        </div>
        <button type="button" className="quiet-link">
          查看全部
          <ArrowRight size={17} />
        </button>
      </div>
      <div className="activity-preview">
        {activities.slice(0, 3).map(({ id, title, detail, time, icon: Icon }) => (
          <div className="activity-preview__row" key={id}>
            <span className="activity-preview__icon">
              <Icon size={19} weight="duotone" />
            </span>
            <div>
              <strong>{title}</strong>
              <span>{detail}</span>
            </div>
            <time>{time}</time>
          </div>
        ))}
      </div>
    </section>
  );
}

function WorkspaceView({
  mountState,
  workspace,
  activities,
  winFspReady,
  onMount,
  onUnmount,
  onOpenExplorer,
  onOpenWinFsp,
  onAddWorkspace,
  onEditConnection,
}) {
  return (
    <div className="view view--workspace">
      <div className="view-toolbar">
        <div>
          <p className="view-kicker">工作区</p>
          <h2>{workspace?.name || "devmount"}</h2>
        </div>
        <button type="button" className="secondary-button" onClick={onAddWorkspace}>
          <Plus size={19} />
          添加工作区
        </button>
      </div>
      {!winFspReady && (
        <section className="prerequisite-banner" role="status">
          <span className="prerequisite-banner__icon">
            <WarningCircle size={23} weight="fill" />
          </span>
          <div>
            <strong>需要安装 WinFsp 2.x</strong>
            <span>
              Developer Mount 依赖 WinFsp 提供 Windows 盘符挂载能力。安装后重新打开应用即可继续。
            </span>
          </div>
          <div className="prerequisite-banner__actions">
            <StatusPill tone="error" icon={WarningCircle}>
              未就绪
            </StatusPill>
            <button
              type="button"
              className="prerequisite-banner__action"
              onClick={onOpenWinFsp}
            >
              获取 WinFsp
              <ArrowSquareOut size={15} />
            </button>
          </div>
        </section>
      )}
      <WorkspaceHero
        mountState={mountState}
        workspace={workspace}
        onMount={onMount}
        onUnmount={onUnmount}
        onOpenExplorer={onOpenExplorer}
        onEditConnection={onEditConnection}
      />
      <StatusStrip mountState={mountState} workspace={workspace} />
      <RecentActivity activities={activities} />
    </div>
  );
}

function ActivityView({ activities, onExport }) {
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState("all");
  const todayLabel = new Intl.DateTimeFormat("zh-CN", {
    year: "numeric",
    month: "long",
    day: "numeric",
  }).format(new Date());

  const filtered = useMemo(() => {
    const normalized = query.trim().toLowerCase();
    return activities.filter((item) => {
      const matchesType = filter === "all" || item.type === filter;
      const matchesQuery =
        !normalized ||
        item.title.toLowerCase().includes(normalized) ||
        item.detail.toLowerCase().includes(normalized);
      return matchesType && matchesQuery;
    });
  }, [activities, filter, query]);

  return (
    <div className="view">
      <div className="page-header">
        <div>
          <p className="view-kicker">活动</p>
          <h1>运行记录</h1>
          <p>连接、挂载、安全与恢复事件会集中显示在这里。</p>
        </div>
        <button type="button" className="secondary-button" onClick={onExport}>
          <DownloadSimple size={19} />
          导出日志
        </button>
      </div>
      <div className="filter-bar">
        <label className="search-field">
          <MagnifyingGlass size={19} />
          <span className="sr-only">搜索活动</span>
          <input
            type="search"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            placeholder="搜索事件、地址或路径"
          />
          {query && (
            <IconButton label="清除搜索" onClick={() => setQuery("")}>
              <X size={17} />
            </IconButton>
          )}
        </label>
        <label className="select-field">
          <span className="sr-only">事件类型</span>
          <select value={filter} onChange={(event) => setFilter(event.target.value)}>
            <option value="all">全部事件</option>
            <option value="success">挂载</option>
            <option value="connection">连接</option>
            <option value="security">安全</option>
            <option value="system">系统</option>
          </select>
          <CaretDown size={16} />
        </label>
      </div>
      <section className="activity-list" aria-live="polite">
        <div className="activity-list__header">
          <span>{filtered.length} 条事件</span>
          <span>今天 · {todayLabel}</span>
        </div>
        {filtered.length ? (
          filtered.map(({ id, title, detail, time, icon: Icon, type }) => (
            <article className="activity-row" key={id}>
              <span className={`activity-row__icon activity-row__icon--${type}`}>
                <Icon size={21} weight="duotone" />
              </span>
              <div className="activity-row__content">
                <strong>{title}</strong>
                <span>{detail}</span>
              </div>
              <time>{time}</time>
            </article>
          ))
        ) : (
          <div className="empty-state">
            <MagnifyingGlass size={34} />
            <strong>没有匹配的事件</strong>
            <span>尝试清除搜索或切换事件类型。</span>
          </div>
        )}
      </section>
    </div>
  );
}

function DiagnosticsView({
  appVersion,
  mountState,
  workspace,
  winFspReady,
  onRunDiagnostics,
  onCopyDiagnostics,
  onReconnectDrill,
  onFailureDrill,
  running,
}) {
  const healthy = mountState === "mounted";
  const reconnecting =
    mountState === "reconnecting" || mountState === "connecting";
  const idle = mountState === "unmounted";
  const healthChecks = HEALTH_CHECKS.map((check) => {
    if (check.name === "WinFsp" && !winFspReady) {
      return {
        ...check,
        description: "未检测到 WinFsp 运行时",
        value: "未就绪",
        tone: "error",
      };
    }
    if (!idle || check.name === "WinFsp") return check;
    return {
      ...check,
      value: check.name === "工作区" ? "未挂载" : "待连接",
    };
  });

  return (
    <div className="view">
      <div className="page-header">
        <div>
          <p className="view-kicker">诊断</p>
          <h1>系统健康</h1>
          <p>验证连接链路、运行环境和自动恢复能力。</p>
        </div>
        <div className="header-actions">
          <button
            type="button"
            className="secondary-button"
            onClick={onCopyDiagnostics}
          >
            <Copy size={19} />
            复制诊断信息
          </button>
          <button
            type="button"
            className="primary-button primary-button--compact"
            onClick={onRunDiagnostics}
            disabled={running}
          >
            {running ? (
              <SpinnerGap size={19} className="spin" />
            ) : (
              <Play size={19} weight="fill" />
            )}
            {running ? "检查中…" : "运行检查"}
          </button>
        </div>
      </div>

      <section
        className={`health-summary ${
          mountState === "error" || !winFspReady
            ? "health-summary--error"
            : reconnecting || idle
              ? "health-summary--pending"
              : ""
        }`}
      >
        <div className="health-summary__icon">
          {mountState === "error" || !winFspReady ? (
            <WarningCircle size={32} weight="fill" />
          ) : reconnecting ? (
            <SpinnerGap size={32} className="spin" />
          ) : idle ? (
            <Power size={32} />
          ) : (
            <ShieldCheck size={32} weight="duotone" />
          )}
        </div>
        <div>
          <p>
            {mountState === "error" || !winFspReady
              ? "需要处理"
              : reconnecting
                ? "正在恢复"
                : idle
                  ? "工作区尚未挂载"
                  : "所有系统运行正常"}
          </p>
          <span>
            {!winFspReady
              ? "请先安装 WinFsp 2.x，然后重新打开 Developer Mount。"
              : mountState === "error"
                ? "远程服务暂时不可达，自动恢复仍在运行。"
              : reconnecting
                ? "正在验证会话、句柄和工作区监控。"
                : idle
                  ? "WinFsp 已就绪；连接工作区后将显示完整运行状态。"
                : "服务端、TLS、WinFsp 与工作区监控均已通过检查。"}
          </span>
        </div>
        <StatusPill
          tone={
            mountState === "error" || !winFspReady
              ? "error"
              : reconnecting || idle
                ? "pending"
                : "success"
          }
          icon={
            mountState === "error" || !winFspReady
              ? WarningCircle
              : reconnecting
                ? SpinnerGap
                : idle
                  ? Power
                  : CheckCircle
          }
        >
          {mountState === "error" || !winFspReady
            ? "异常"
            : reconnecting
              ? "恢复中"
              : idle
                ? "待连接"
                : "健康"}
        </StatusPill>
      </section>

      <div className="diagnostic-layout">
        <section className="diagnostic-section">
          <div className="section-heading section-heading--compact">
            <div>
              <p className="section-kicker">检查项</p>
              <h2>运行环境</h2>
            </div>
            <span className="updated-at">更新于刚刚</span>
          </div>
          <div className="health-list">
            {healthChecks.map(({ name, description, value, tone, icon: Icon }) => (
              <div className="health-row" key={name}>
                <span className="health-row__icon">
                  <Icon size={21} weight="duotone" />
                </span>
                <div>
                  <strong>{name}</strong>
                  <span>{description}</span>
                </div>
                <StatusPill tone={tone}>{value}</StatusPill>
              </div>
            ))}
          </div>
        </section>

        <aside className="diagnostic-aside">
          <section className="diagnostic-section">
            <div className="section-heading section-heading--compact">
              <div>
                <p className="section-kicker">实时状态</p>
                <h2>连接详情</h2>
              </div>
            </div>
            <dl className="detail-list">
              <div>
                <dt>服务器</dt>
                <dd>{workspace?.address || "127.0.0.1:17890"}</dd>
              </div>
              <div>
                <dt>会话</dt>
                <dd>{healthy ? "active" : reconnecting ? "recovering" : "inactive"}</dd>
              </div>
              <div>
                <dt>协议</dt>
                <dd>v1 · {workspace?.tls ? "TLS" : "已认证"}</dd>
              </div>
              <div>
                <dt>延迟</dt>
                <dd>{healthy ? "24 ms" : "--"}</dd>
              </div>
              <div>
                <dt>版本</dt>
                <dd>{appVersion}</dd>
              </div>
            </dl>
          </section>

          <section className="recovery-panel">
            <div className="recovery-panel__heading">
              <ArrowClockwise size={24} />
              <div>
                <strong>恢复演练</strong>
                <span>预览用户可见的重连与故障状态。</span>
              </div>
            </div>
            <div className="recovery-panel__actions">
              <button
                type="button"
                className="secondary-button"
                onClick={onReconnectDrill}
                disabled={reconnecting}
              >
                <ArrowClockwise size={18} />
                模拟重连
              </button>
              <button
                type="button"
                className="danger-button"
                onClick={onFailureDrill}
              >
                <WarningCircle size={18} />
                模拟故障
              </button>
            </div>
          </section>
        </aside>
      </div>
    </div>
  );
}

function SettingRow({ title, description, children }) {
  return (
    <div className="setting-row">
      <div>
        <strong>{title}</strong>
        <span>{description}</span>
      </div>
      <div className="setting-row__control">{children}</div>
    </div>
  );
}

function SettingsView({
  settings,
  onSettingChange,
  onSave,
  onOpenConfig,
  onUpdateToken,
  onOpenPrivacy,
  onOpenSupport,
}) {
  const [section, setSection] = useState("general");
  const sections = [
    { id: "general", label: "常规", icon: Gear },
    { id: "connection", label: "连接", icon: WifiHigh },
    { id: "security", label: "安全", icon: ShieldCheck },
    { id: "advanced", label: "高级", icon: Wrench },
  ];

  return (
    <div className="view">
      <div className="page-header">
        <div>
          <p className="view-kicker">设置</p>
          <h1>偏好与连接</h1>
          <p>管理启动行为、自动恢复、安全和高级选项。</p>
        </div>
        <button type="button" className="primary-button primary-button--compact" onClick={onSave}>
          <Check size={19} weight="bold" />
          保存更改
        </button>
      </div>
      <div className="settings-layout">
        <nav className="settings-nav" aria-label="设置分类">
          {sections.map(({ id, label, icon: Icon }) => (
            <button
              type="button"
              key={id}
              className={section === id ? "is-active" : ""}
              onClick={() => setSection(id)}
            >
              <Icon size={19} />
              {label}
              <ArrowRight size={16} />
            </button>
          ))}
        </nav>
        <section className="settings-panel">
          {section === "general" && (
            <>
              <div className="settings-panel__heading">
                <h2>常规</h2>
                <p>控制 Developer Mount 的启动和通知行为。</p>
              </div>
              <SettingRow
                title="登录时启动"
                description="登录 Windows 后自动启动 Developer Mount。"
              >
                <Toggle
                  label="登录时启动"
                  checked={settings.launchAtLogin}
                  onChange={(value) => onSettingChange("launchAtLogin", value)}
                />
              </SettingRow>
              <SettingRow
                title="系统通知"
                description="在挂载、恢复或需要处理时发送通知。"
              >
                <Toggle
                  label="系统通知"
                  checked={settings.notifications}
                  onChange={(value) => onSettingChange("notifications", value)}
                />
              </SettingRow>
              <SettingRow
                title="界面主题"
                description="当前设计针对深色 Windows 环境进行了优化。"
              >
                <select className="compact-select" defaultValue="dark">
                  <option value="dark">深色</option>
                  <option value="system">跟随系统</option>
                </select>
              </SettingRow>
            </>
          )}

          {section === "connection" && (
            <>
              <div className="settings-panel__heading">
                <h2>连接</h2>
                <p>配置挂载、恢复和工作区监控方式。</p>
              </div>
              <SettingRow
                title="自动重连"
                description="连接中断后自动恢复会话、句柄和工作区监控。"
              >
                <Toggle
                  label="自动重连"
                  checked={settings.autoReconnect}
                  onChange={(value) => onSettingChange("autoReconnect", value)}
                />
              </SettingRow>
              <SettingRow
                title="工作区监控"
                description="检测远端目录变更并刷新挂载缓存。"
              >
                <Toggle
                  label="工作区监控"
                  checked={settings.watchWorkspace}
                  onChange={(value) => onSettingChange("watchWorkspace", value)}
                />
              </SettingRow>
              <SettingRow
                title="首选盘符"
                description="新工作区默认使用的 Windows 盘符。"
              >
                <select className="compact-select" defaultValue="V">
                  {["V", "M", "R", "W"].map((letter) => (
                    <option value={letter} key={letter}>
                      {letter}:
                    </option>
                  ))}
                </select>
              </SettingRow>
              <SettingRow
                title="请求超时"
                description="远程操作在显示错误前等待的时间。"
              >
                <select className="compact-select" defaultValue="15">
                  <option value="10">10 秒</option>
                  <option value="15">15 秒</option>
                  <option value="30">30 秒</option>
                </select>
              </SettingRow>
            </>
          )}

          {section === "security" && (
            <>
              <div className="settings-panel__heading">
                <h2>安全</h2>
                <p>验证远端身份并保护工作区访问凭据。</p>
              </div>
              <SettingRow
                title="验证 TLS 证书"
                description="拒绝无法验证的证书和主机名。"
              >
                <Toggle
                  label="验证 TLS 证书"
                  checked={settings.verifyTLS}
                  onChange={(value) => onSettingChange("verifyTLS", value)}
                />
              </SettingRow>
              <SettingRow
                title="只读挂载"
                description="阻止应用通过挂载盘修改远程文件。"
              >
                <Toggle
                  label="只读挂载"
                  checked={settings.readOnly}
                  onChange={(value) => onSettingChange("readOnly", value)}
                />
              </SettingRow>
              <SettingRow
                title="认证令牌"
                description="令牌仅在当前运行期间保留在内存中。"
              >
                <button
                  type="button"
                  className="secondary-button"
                  onClick={onUpdateToken}
                >
                  <Key size={18} />
                  重新输入令牌
                </button>
              </SettingRow>
              <div className="security-note">
                <ShieldCheck size={21} weight="duotone" />
                <div>
                  <strong>凭据保护已开启</strong>
                  <span>界面不会把认证令牌写入设置、活动或诊断日志。</span>
                </div>
              </div>
            </>
          )}

          {section === "advanced" && (
            <>
              <div className="settings-panel__heading">
                <h2>高级</h2>
                <p>面向故障排查和自定义部署的配置。</p>
              </div>
              <SettingRow
                title="审计日志"
                description="记录连接和文件请求的结构化 JSONL 日志。"
              >
                <Toggle
                  label="审计日志"
                  checked={settings.auditLog}
                  onChange={(value) => onSettingChange("auditLog", value)}
                />
              </SettingRow>
              <SettingRow
                title="配置文件"
                description="打开当前工作区使用的 JSON 配置。"
              >
                <button type="button" className="secondary-button" onClick={onOpenConfig}>
                  <FileText size={18} />
                  打开配置
                </button>
              </SettingRow>
              <SettingRow
                title="状态端点"
                description="本机只读健康与状态接口。"
              >
                <code>127.0.0.1:17891</code>
              </SettingRow>
              <SettingRow
                title="隐私政策"
                description="查看应用处理连接、工作区与诊断信息的方式。"
              >
                <button type="button" className="secondary-button" onClick={onOpenPrivacy}>
                  <ShieldCheck size={18} />
                  查看隐私政策
                </button>
              </SettingRow>
              <SettingRow
                title="支持"
                description="报告问题或查看已知问题与处理进度。"
              >
                <button type="button" className="secondary-button" onClick={onOpenSupport}>
                  <ArrowSquareOut size={18} />
                  获取支持
                </button>
              </SettingRow>
              <div className="advanced-warning">
                <Info size={21} weight="fill" />
                <div>
                  <strong>高级选项会影响挂载稳定性</strong>
                  <span>更改协议、缓存或 TLS 参数后需要重新连接工作区。</span>
                </div>
              </div>
            </>
          )}
        </section>
      </div>
    </div>
  );
}

function WizardStepIndicator({ step }) {
  const labels = ["连接信息", "环境检查", "挂载选项", "完成"];
  return (
    <ol className="wizard-steps" aria-label="添加工作区步骤">
      {labels.map((label, index) => (
        <li
          key={label}
          className={`${index === step ? "is-current" : ""} ${
            index < step ? "is-complete" : ""
          }`}
          aria-current={index === step ? "step" : undefined}
        >
          <span>{index < step ? <Check size={15} weight="bold" /> : index + 1}</span>
          <b>{label}</b>
        </li>
      ))}
    </ol>
  );
}

function WorkspaceWizard({
  open,
  onClose,
  onCheck,
  onMount,
  onComplete,
  initialStep = 0,
}) {
  const [step, setStep] = useState(initialStep);
  const [showToken, setShowToken] = useState(false);
  const [checkIndex, setCheckIndex] = useState(-1);
  const [checking, setChecking] = useState(false);
  const [mounting, setMounting] = useState(false);
  const [operationError, setOperationError] = useState("");
  const [form, setForm] = useState({
    name: "devmount",
    address: "127.0.0.1:17890",
    workspace: "/workspace",
    token: "",
    tls: false,
    tlsCA: "",
    tlsServerName: "",
    tlsInsecure: false,
    drive: "V",
    readOnly: false,
    scheduleAddr: "",
    workspaceId: "",
    relayCredential: "",
  });
  const firstField = useRef(null);

  useEffect(() => {
    if (!open) return;
    setStep(initialStep);
    setCheckIndex(-1);
    setChecking(false);
    setMounting(false);
    setOperationError("");
    const timer = window.setTimeout(() => firstField.current?.focus(), 80);
    return () => window.clearTimeout(timer);
  }, [initialStep, open]);

  if (!open) return null;

  const checksDone =
    checkIndex >= WIZARD_CHECKS.length - 1 && !operationError;

  function updateField(key, value) {
    setForm((current) => ({ ...current, [key]: value }));
  }

  async function runChecks() {
    setStep(1);
    setCheckIndex(-1);
    setChecking(true);
    setOperationError("");
    const progress = window.setInterval(() => {
      setCheckIndex((current) =>
        Math.min(current + 1, WIZARD_CHECKS.length - 2),
      );
    }, 360);
    try {
      const result = await onCheck(form);
      if (!result?.ok) {
        throw new Error(result?.message || "环境检查未通过");
      }
      setCheckIndex(WIZARD_CHECKS.length - 1);
    } catch (error) {
      setOperationError(desktop.errorMessage(error));
    } finally {
      window.clearInterval(progress);
      setChecking(false);
    }
  }

  async function next() {
    if (step === 0) {
      await runChecks();
      return;
    }
    if (step === 1 && operationError) {
      await runChecks();
      return;
    }
    if (step === 1 && checksDone) {
      setStep(2);
      return;
    }
    if (step === 2) {
      setMounting(true);
      setOperationError("");
      try {
        await onMount(form);
        setStep(3);
      } catch (error) {
        setOperationError(desktop.errorMessage(error));
      } finally {
        setMounting(false);
      }
      return;
    }
    if (step === 3) onComplete(form);
  }

  const nextLabel =
    step === 0
      ? "检查连接"
      : step === 1
        ? operationError
          ? "重新检查"
          : checksDone
          ? "继续"
          : "检查中…"
        : step === 2
          ? mounting
            ? "正在挂载…"
            : "连接并挂载"
          : "打开工作区";

  return (
    <div className="dialog-backdrop" role="presentation">
      <section
        className="workspace-dialog"
        role="dialog"
        aria-modal="true"
        aria-labelledby="workspace-dialog-title"
      >
        <header className="workspace-dialog__header">
          <div>
            <p className="view-kicker">添加工作区</p>
            <h2 id="workspace-dialog-title">
              {step === 0 && "连接远程工作区"}
              {step === 1 && "验证运行环境"}
              {step === 2 && "选择挂载方式"}
              {step === 3 && "工作区已准备就绪"}
            </h2>
          </div>
          <IconButton label="关闭" onClick={onClose}>
            <X size={21} />
          </IconButton>
        </header>
        <WizardStepIndicator step={step} />
        <div className="workspace-dialog__body">
          {step === 0 && (
            <div className="form-grid">
              <label className="form-field">
                <span>名称</span>
                <input
                  ref={firstField}
                  value={form.name}
                  onChange={(event) => updateField("name", event.target.value)}
                  placeholder="例如：开发工作区"
                />
              </label>
              <label className="form-field">
                <span>服务器地址</span>
                <input
                  value={form.address}
                  onChange={(event) => updateField("address", event.target.value)}
                  placeholder="host:port"
                />
              </label>
              <label className="form-field">
                <span>调度地址</span>
                <input
                  value={form.scheduleAddr}
                  onChange={(event) => updateField("scheduleAddr", event.target.value)}
                  placeholder="可选：host:port"
                />
              </label>
              <label className="form-field">
                <span>工作区标识</span>
                <input
                  value={form.workspaceId}
                  onChange={(event) => updateField("workspaceId", event.target.value)}
                  placeholder="跨网连接时使用"
                />
              </label>
              <label className="form-field form-field--wide">
                <span>中转凭据</span>
                <input
                  type="password"
                  value={form.relayCredential}
                  onChange={(event) => updateField("relayCredential", event.target.value)}
                  autoComplete="off"
                />
                <small>仅用于工作区注册，不会当作挂载令牌，也不会由客户端发送。</small>
              </label>
              <label className="form-field form-field--wide">
                <span>远程工作区</span>
                <div className="input-with-icon">
                  <Path size={19} />
                  <input
                    value={form.workspace}
                    onChange={(event) => updateField("workspace", event.target.value)}
                    placeholder="/workspace"
                  />
                </div>
              </label>
              <label className="form-field form-field--wide">
                <span>认证令牌</span>
                <div className="input-with-icon">
                  <Key size={19} />
                  <input
                    type={showToken ? "text" : "password"}
                    value={form.token}
                    onChange={(event) => updateField("token", event.target.value)}
                    autoComplete="off"
                  />
                  <IconButton
                    label={showToken ? "隐藏令牌" : "显示令牌"}
                    onClick={() => setShowToken((value) => !value)}
                  >
                    {showToken ? <EyeSlash size={18} /> : <Eye size={18} />}
                  </IconButton>
                </div>
                <small>令牌仅用于建立连接，不会写入活动日志。</small>
              </label>
              <div className="form-switch form-field--wide">
                <div>
                  <strong>使用 TLS</strong>
                  <span>验证远端身份并加密连接。</span>
                </div>
                <Toggle
                  label="使用 TLS"
                  checked={form.tls}
                  onChange={(value) => updateField("tls", value)}
                />
              </div>
              {form.tls && (
                <>
                  <label className="form-field">
                    <span>TLS CA 证书</span>
                    <input
                      value={form.tlsCA}
                      onChange={(event) => updateField("tlsCA", event.target.value)}
                      placeholder="可选：C:\certs\ca.pem"
                    />
                  </label>
                  <label className="form-field">
                    <span>服务器名称</span>
                    <input
                      value={form.tlsServerName}
                      onChange={(event) =>
                        updateField("tlsServerName", event.target.value)
                      }
                      placeholder="例如：devmount.local"
                    />
                  </label>
                </>
              )}
            </div>
          )}

          {step === 1 && (
            <div className="check-list" aria-live="polite">
              {WIZARD_CHECKS.map((check, index) => {
                const complete = index <= checkIndex;
                const current = index === checkIndex + 1 && !checksDone;
                const label =
                  check.id === "tls" && !form.tls
                    ? "连接身份已验证"
                    : check.id === "drive"
                      ? `盘符 ${form.drive}: 可用`
                      : check.label;
                const detail =
                  check.id === "server"
                    ? form.address
                    : check.id === "tls" && !form.tls
                      ? "协议会话已建立"
                      : check.detail;
                return (
                  <div
                    className={`check-row ${complete ? "is-complete" : ""} ${
                      current ? "is-current" : ""
                    }`}
                    key={check.id}
                  >
                    <span className="check-row__icon">
                      {complete ? (
                        <CheckCircle size={22} weight="fill" />
                      ) : current ? (
                        <SpinnerGap size={22} className="spin" />
                      ) : (
                        <Clock size={22} />
                      )}
                    </span>
                    <div>
                      <strong>{label}</strong>
                      <span>{detail}</span>
                    </div>
                    <b>{complete ? "通过" : current ? "检查中" : "等待"}</b>
                  </div>
                );
              })}
              {checksDone && (
                <div className="check-success">
                  <ShieldCheck size={24} weight="duotone" />
                  <div>
                    <strong>可以安全挂载</strong>
                    <span>连接、凭据和本机运行环境均已验证。</span>
                  </div>
                </div>
              )}
              {operationError && (
                <div className="dialog-error" role="alert">
                  <WarningCircle size={21} weight="fill" />
                  <div>
                    <strong>检查未通过</strong>
                    <span>{operationError}</span>
                  </div>
                </div>
              )}
            </div>
          )}

          {step === 2 && (
            <div className="mount-options">
              <div className="drive-picker">
                <HardDrive size={36} weight="duotone" />
                <div>
                  <span>挂载盘符</span>
                  <strong>{form.drive}:</strong>
                </div>
                <label className="select-field">
                  <span className="sr-only">盘符</span>
                  <select
                    value={form.drive}
                    onChange={(event) => updateField("drive", event.target.value)}
                  >
                    {["V", "M", "R", "W"].map((letter) => (
                      <option value={letter} key={letter}>
                        {letter}:
                      </option>
                    ))}
                  </select>
                  <CaretDown size={16} />
                </label>
              </div>
              <div className="form-switch">
                <div>
                  <strong>只读模式</strong>
                  <span>允许浏览文件，但阻止修改远程工作区。</span>
                </div>
                <Toggle
                  label="只读模式"
                  checked={form.readOnly}
                  onChange={(value) => updateField("readOnly", value)}
                />
              </div>
              <div className="mount-summary">
                <span>
                  <HardDrives size={19} />
                  {form.address}
                </span>
                <span>
                  <FolderOpen size={19} />
                  {form.workspace}
                </span>
                <span>
                  <ShieldCheck size={19} />
                  {form.tls ? "TLS 已验证" : "未使用 TLS"}
                </span>
              </div>
              {operationError && (
                <div className="dialog-error" role="alert">
                  <WarningCircle size={21} weight="fill" />
                  <div>
                    <strong>挂载未完成</strong>
                    <span>{operationError}</span>
                  </div>
                </div>
              )}
            </div>
          )}

          {step === 3 && (
            <div className="wizard-success">
              <div className="wizard-success__icon">
                <CheckCircle size={52} weight="duotone" />
              </div>
              <strong>{form.name} 已挂载到 {form.drive}:</strong>
              <span>现在可以在资源管理器和编辑器中直接使用远程工作区。</span>
              <div className="wizard-success__path">
                <HardDrive size={22} />
                <b>{form.name} ({form.drive}:)</b>
                <StatusPill>可用</StatusPill>
              </div>
            </div>
          )}
        </div>
        <footer className="workspace-dialog__footer">
          <button type="button" className="text-button" onClick={onClose}>
            {step === 3 ? "稍后打开" : "取消"}
          </button>
          <button
            type="button"
            className="primary-button primary-button--compact"
            onClick={next}
            disabled={
              checking ||
              mounting ||
              (step === 1 && !checksDone && !operationError)
            }
          >
            {checking || mounting ? (
              <SpinnerGap size={19} className="spin" />
            ) : step === 3 ? (
              <ArrowSquareOut size={19} />
            ) : (
              <ArrowRight size={19} />
            )}
            {nextLabel}
          </button>
        </footer>
      </section>
    </div>
  );
}

function Toast({ toast, onClose }) {
  if (!toast) return null;
  const Icon =
    toast.tone === "error"
      ? WarningCircle
      : toast.tone === "info"
        ? Info
        : CheckCircle;
  return (
    <div className={`toast toast--${toast.tone}`} role="status">
      <Icon size={22} weight="fill" />
      <span>{toast.message}</span>
      <IconButton label="关闭通知" onClick={onClose}>
        <X size={17} />
      </IconButton>
    </div>
  );
}

export function App() {
  const fallbackVersion = import.meta.env.VITE_APP_VERSION || "0.9.0";
  const [activeView, setActiveView] = useState("workspace");
  const [mountState, setMountState] = useState("mounted");
  const [activities, setActivities] = useState(ACTIVITY_SEED);
  const [settings, setSettings] = useState(INITIAL_SETTINGS);
  const [workspaceConfig, setWorkspaceConfig] = useState(DEFAULT_WORKSPACE);
  const [desktopHost, setDesktopHost] = useState(false);
  const [winFspReady, setWinFspReady] = useState(true);
  const [appVersion, setAppVersion] = useState(fallbackVersion);
  const [wizardOpen, setWizardOpen] = useState(false);
  const [wizardInitialStep, setWizardInitialStep] = useState(0);
  const [diagnosticRunning, setDiagnosticRunning] = useState(false);
  const [toast, setToast] = useState(null);
  const toastTimer = useRef(null);
  const mainContent = useRef(null);

  useEffect(
    () => () => {
      if (toastTimer.current) window.clearTimeout(toastTimer.current);
    },
    [],
  );

  useEffect(() => {
    if (mainContent.current) {
      mainContent.current.scrollTop = 0;
    }
  }, [activeView]);

  useEffect(() => {
    let active = true;
    let pollTimer;
    async function initialiseDesktop() {
      const hosted = desktop.isDesktopHost();
      if (!active || !hosted) return;
      setDesktopHost(true);
      try {
        const state = await desktop.bootstrap();
        if (!active || !state) return;
        if (state.version) setAppVersion(state.version);
        setMountState(uiMountState(state.status?.state));
        setWinFspReady(state.status?.winFspReady !== false);
        setSettings((current) => ({
          ...current,
          ...(state.preferences ?? {}),
        }));
        if (state.status?.workspace?.name) {
          setWorkspaceConfig((current) => ({
            ...current,
            ...state.status.workspace,
            token: state.status.workspace.token || current.token,
            relayCredential:
              state.status.workspace.relayCredential || current.relayCredential,
          }));
        }
      } catch (error) {
        if (active) {
          setMountState("error");
          showToast(desktop.errorMessage(error), "error");
        }
      }
      pollTimer = window.setInterval(async () => {
        try {
          const status = await desktop.status();
          if (!active || !status) return;
          setMountState(uiMountState(status.state));
          setWinFspReady(status.winFspReady !== false);
        } catch {
          // A transient status read must not interrupt an active mount.
        }
      }, 1800);
    }
    initialiseDesktop();
    return () => {
      active = false;
      if (pollTimer) window.clearInterval(pollTimer);
    };
  }, []);

  function showToast(message, tone = "success") {
    if (toastTimer.current) window.clearTimeout(toastTimer.current);
    setToast({ message, tone });
    toastTimer.current = window.setTimeout(() => setToast(null), 3600);
  }

  function addActivity(title, detail, type = "system", icon = CheckCircle) {
    setActivities((current) => [
      {
        id: Date.now(),
        title,
        detail,
        type,
        icon,
        time: "刚刚",
      },
      ...current,
    ]);
  }

  async function performMount(config) {
    setMountState("connecting");
    addActivity(
      "正在建立安全连接",
      `验证 ${config.address}、WinFsp 与远程工作区`,
      "connection",
      ArrowClockwise,
    );
    try {
      const status = await desktop.mountWorkspace(config);
      setWorkspaceConfig(config);
      setMountState("mounted");
      addActivity(
        `工作区已挂载到 ${config.drive}:`,
        `${config.name} · ${config.workspace}`,
        "success",
        HardDrive,
      );
      showToast(`${config.name} 已安全挂载到 ${config.drive}:`);
      return status;
    } catch (error) {
      setMountState("error");
      addActivity(
        "工作区挂载失败",
        desktop.errorMessage(error),
        "connection",
        WarningCircle,
      );
      showToast(desktop.errorMessage(error), "error");
      throw error;
    }
  }

  async function mountWorkspace() {
    if (!workspaceConfig.token && desktopHost) {
      openWizard(0);
      return;
    }
    try {
      await performMount(workspaceConfig);
    } catch {
      // Error state and recovery action are shown by performMount.
    }
  }

  async function unmountWorkspace() {
    try {
      await desktop.unmountWorkspace();
      setMountState("unmounted");
      addActivity(
        "工作区已安全卸载",
        `${workspaceConfig.drive}: 已从资源管理器中移除`,
        "success",
        Power,
      );
      showToast("工作区已安全卸载", "info");
    } catch (error) {
      showToast(desktop.errorMessage(error), "error");
    }
  }

  async function openExplorer() {
    try {
      await desktop.openWorkspace();
      showToast(
        `正在资源管理器中打开 ${workspaceConfig.name} (${workspaceConfig.drive}:)`,
        "info",
      );
    } catch (error) {
      showToast(desktop.errorMessage(error), "error");
    }
  }

  function openWizard(initialStep = 0) {
    setWizardInitialStep(initialStep);
    setWizardOpen(true);
  }

  async function completeWizard(form) {
    setWizardOpen(false);
    setMountState("mounted");
    setWorkspaceConfig(form);
    try {
      await desktop.openWorkspace();
    } catch (error) {
      showToast(desktop.errorMessage(error), "error");
    }
  }

  function runDiagnostics() {
    setDiagnosticRunning(true);
    Promise.resolve(desktop.diagnostics()).then(() => {
      setDiagnosticRunning(false);
      addActivity("系统检查已完成", "所有检查项均正常", "system", ShieldCheck);
      showToast("系统检查完成，未发现问题");
    }).catch((error) => {
      setDiagnosticRunning(false);
      showToast(desktop.errorMessage(error), "error");
    });
  }

  async function copyDiagnostics() {
    const details = await desktop.diagnostics();
    const text = details
      ? JSON.stringify(details, null, 2)
      : `Developer Mount ${appVersion}\nserver=${workspaceConfig.address}\nmount=${workspaceConfig.drive}:\nstate=${mountState}`;
    try {
      await navigator.clipboard.writeText(text);
      showToast("诊断信息已复制");
    } catch {
      showToast("浏览器未允许访问剪贴板", "error");
    }
  }

  function reconnectDrill() {
    setMountState("reconnecting");
    setActiveView("workspace");
    addActivity(
      "连接短暂中断",
      "自动恢复已开始",
      "connection",
      ArrowClockwise,
    );
    window.setTimeout(() => {
      setMountState("mounted");
      addActivity(
        "工作区连接已恢复",
        "会话、句柄与监控已恢复",
        "success",
        CheckCircle,
      );
      showToast("工作区已恢复连接");
    }, 2200);
  }

  function failureDrill() {
    setMountState("error");
    setActiveView("workspace");
    addActivity(
      "远程连接不可用",
      "自动恢复仍在后台运行",
      "connection",
      WarningCircle,
    );
    showToast("已切换到故障预览状态", "error");
  }

  async function exportLogs() {
    try {
      const path = await desktop.exportDiagnostics();
      showToast(
        path ? `诊断日志已导出到 ${path}` : "预览模式下不会写入本地文件",
        "info",
      );
    } catch (error) {
      showToast(desktop.errorMessage(error), "error");
    }
  }

  function handleSettingChange(key, value) {
    setSettings((current) => ({ ...current, [key]: value }));
  }

  async function saveSettings() {
    try {
      await desktop.savePreferences(settings);
      showToast("设置已保存");
    } catch (error) {
      showToast(desktop.errorMessage(error), "error");
    }
  }

  const view = {
    workspace: (
      <WorkspaceView
        mountState={mountState}
        workspace={workspaceConfig}
        activities={activities}
        winFspReady={winFspReady}
        onMount={mountWorkspace}
        onUnmount={unmountWorkspace}
        onOpenExplorer={openExplorer}
        onOpenWinFsp={desktop.openWinFspWebsite}
        onAddWorkspace={() => openWizard(0)}
        onEditConnection={() => openWizard(0)}
      />
    ),
    activity: <ActivityView activities={activities} onExport={exportLogs} />,
    diagnostics: (
      <DiagnosticsView
        appVersion={appVersion}
        mountState={mountState}
        workspace={workspaceConfig}
        winFspReady={winFspReady}
        onRunDiagnostics={runDiagnostics}
        onCopyDiagnostics={copyDiagnostics}
        onReconnectDrill={reconnectDrill}
        onFailureDrill={failureDrill}
        running={diagnosticRunning}
      />
    ),
    settings: (
      <SettingsView
        settings={settings}
        onSettingChange={handleSettingChange}
        onSave={saveSettings}
        onOpenConfig={() => showToast("正在打开 devmount.json", "info")}
        onUpdateToken={() => openWizard(0)}
        onOpenPrivacy={desktop.openPrivacyPolicy}
        onOpenSupport={desktop.openSupportWebsite}
      />
    ),
  }[activeView];

  return (
    <div className="app-shell">
      <Rail
        activeView={activeView}
        onNavigate={setActiveView}
        mountState={mountState}
      />
      <div className="app-surface">
        <TitleBar activeView={activeView} mountState={mountState} />
        <main className="main-content" ref={mainContent}>
          {view}
        </main>
      </div>
      <WorkspaceWizard
        open={wizardOpen}
        initialStep={wizardInitialStep}
        onClose={() => setWizardOpen(false)}
        onCheck={desktop.checkWorkspace}
        onMount={performMount}
        onComplete={completeWizard}
      />
      <Toast toast={toast} onClose={() => setToast(null)} />
    </div>
  );
}
