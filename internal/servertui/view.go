package servertui

import (
	"fmt"
	"strings"
	"time"

	"developer-mount/internal/server"
)

// Data is one sample of the running server. It never includes the auth token.
type Data struct {
	Status       server.ServerStatus
	Health       server.HealthStatus
	Runtime      server.RuntimeSnapshot
	Sessions     []server.SessionInfo
	Logs         []string
	TLS          bool
	ScheduleAddr string
	WorkspaceID  string
	ServeError   string
}

// Screen is one console frame.
type Screen struct {
	Data
	Width  int
	Height int
	Page   int
	Help   bool
	Scroll int
	Now    time.Time
}

// Render draws the overview, the runtime page, or help.
// Each line is padded to Width-1 columns so a Windows console does not wrap.
func Render(s Screen) string {
	cols := s.Width - 1
	if cols < 20 {
		cols = 20
	}
	rows := s.Height
	if rows < 8 {
		rows = 8
	}
	var lines []string
	switch {
	case s.Width < 60 || s.Height < 18:
		lines = []string{headerLine(s, cols), pad("窗口太小，请拉大终端。", cols), footerLine(cols)}
	case s.Help:
		lines = []string{headerLine(s, cols), statsLine(s, cols)}
		lines = append(lines, helpPanel(cols)...)
		lines = append(lines, footerLine(cols))
	case s.Page == 1:
		lines = runtimeLines(s, cols, rows)
	default:
		lines = overviewLines(s, cols, rows)
	}
	return finish(lines, cols, rows)
}

// ApplyKey updates the page, help, and scroll. It reports whether the operator asked to quit.
func ApplyKey(s *Screen, key string) bool {
	switch key {
	case "q", "Q", "ctrl-c":
		return true
	case "?":
		s.Help = !s.Help
	case "esc":
		s.Help = false
	case "1":
		s.Page = 0
	case "2":
		s.Page = 1
	case "up", "k":
		s.Scroll++
	case "down", "j":
		if s.Scroll > 0 {
			s.Scroll--
		}
	case "home", "g":
		s.Scroll = len(s.Logs)
	case "end", "G":
		s.Scroll = 0
	}
	return false
}

// Select decides whether to open the console. auto follows the terminal.
func Select(requested string, terminal bool) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(requested)) {
	case "", "auto":
		return terminal, nil
	case "log":
		return false, nil
	case "tui":
		if !terminal {
			return false, fmt.Errorf("tui requires a terminal")
		}
		return true, nil
	default:
		return false, fmt.Errorf("unknown view %q", requested)
	}
}

func overviewLines(s Screen, cols, rows int) []string {
	infoN := 4
	sessN := len(s.Sessions) + 1
	if len(s.Sessions) == 0 {
		sessN = 2
	}
	if sessN > 5 {
		sessN = 5
	}
	budget := rows - 4
	if budget < 1 {
		budget = 1
	}
	logN := budget - (infoN + 2) - (sessN + 2) - 2
	for logN < 3 && sessN > 2 {
		sessN--
		logN = budget - (infoN + 2) - (sessN + 2) - 2
	}
	if logN < 1 {
		logN = 1
	}
	lines := []string{headerLine(s, cols), statsLine(s, cols)}
	lines = append(lines, infoPanel(s, cols, infoN)...)
	lines = append(lines, sessionPanel(s, cols, sessN)...)
	lines = append(lines, logPanel(s.Logs, cols, logN, s.Scroll)...)
	lines = append(lines, footerLine(cols))
	return lines
}

func runtimeLines(s Screen, cols, rows int) []string {
	ctrlN, cacheN := 5, 4
	budget := rows - 4
	if budget < 1 {
		budget = 1
	}
	faultN := budget - (ctrlN + 2) - (cacheN + 2) - 2
	if faultN < 1 {
		faultN = 1
	}
	lines := []string{headerLine(s, cols), statsLine(s, cols)}
	lines = append(lines, controlPanel(s, cols, ctrlN)...)
	lines = append(lines, cachePanel(s, cols, cacheN)...)
	lines = append(lines, faultPanel(s, cols, faultN)...)
	lines = append(lines, footerLine(cols))
	return lines
}

func headerLine(s Screen, cols int) string {
	left := "Developer Mount 服务端"
	page := "总览"
	if s.Page == 1 {
		page = "运行"
	}
	right := strings.TrimSpace(page + "  " + s.Status.Addr + "  " + formatUptime(time.Duration(s.Status.UptimeSeconds)*time.Second))
	gap := cols - displayWidth(left) - displayWidth(right)
	if gap < 1 {
		return pad(clip(left+"  "+s.Status.Addr, cols), cols)
	}
	return cyan + bold + left + reset + strings.Repeat(" ", gap) + right
}

func statsLine(s Screen, cols int) string {
	label := healthLabel(s.Health.Status)
	text := fmt.Sprintf("%s    连接 %d    请求 %d    错误 %d    拒绝 %d    会话 %d/%d",
		label,
		s.Status.Runtime.ActiveConnections,
		s.Status.Runtime.TotalRequests,
		s.Status.Runtime.ErrorResponses,
		s.Status.Runtime.RejectedConnections,
		s.Status.Runtime.ActiveSessions,
		s.Status.Runtime.Sessions,
	)
	line := pad(clip(text, cols), cols)
	return paintWord(line, label, healthColor(s.Health.Status))
}

func footerLine(cols int) string {
	return dim + pad(clip("q 退出    ? 帮助    1 总览    2 运行    j/k 滚动事件", cols), cols) + reset
}

func infoPanel(s Screen, width, body int) []string {
	root := s.Status.RootPath
	if root == "" {
		root = "-"
	}
	tls := "停用"
	if s.TLS {
		tls = "启用"
	}
	schedule := "调度  未注册"
	if s.WorkspaceID != "" {
		schedule = "调度  " + s.WorkspaceID
		if s.ScheduleAddr != "" {
			schedule += "  " + s.ScheduleAddr
		}
	}
	rows := []string{
		paintWord("根目录  "+root, "", ""),
		paintWord("监听  "+s.Status.Addr+"    TLS "+tls, tls, tlsColor(s.TLS)),
		paintWord(fmt.Sprintf("版本  %s    日志 %d    监视 %s", blank(s.Status.Version), s.Status.JournalRetention, watchLabel(s.Health)), watchLabel(s.Health), watchColor(s.Health)),
		schedule,
	}
	if s.ServeError != "" {
		rows[3] = paintWord("启动失败  "+s.ServeError, "启动失败", red)
	}
	return panel("服务", fitRows(rows, body, contentWidth(width)), width)
}

func sessionPanel(s Screen, width, body int) []string {
	inner := contentWidth(width)
	idW, clientW, stateW, whenW := sessionWidths(inner)
	rows := []string{plainRow([]string{"会话", "客户端", "状态", "到期"}, []int{idW, clientW, stateW, whenW})}
	if len(s.Sessions) == 0 {
		rows = append(rows, "还没有会话")
	}
	limit := body - 1
	if limit < 0 {
		limit = 0
	}
	items := append([]server.SessionInfo(nil), s.Sessions...)
	if len(items) > limit {
		items = items[len(items)-limit:]
	}
	for _, item := range items {
		client := item.ClientInstanceID
		if client == "" {
			client = "-"
		}
		when := "-"
		if !item.ExpiresAt.IsZero() {
			when = item.ExpiresAt.Format("15:04:05")
		}
		state := sessionLabel(item.State)
		row := plainRow([]string{fmt.Sprintf("%d", item.ID), client, state, when}, []int{idW, clientW, stateW, whenW})
		rows = append(rows, paintWord(row, state, sessionColor(item.State)))
	}
	return panel("会话", fitRows(rows, body, inner), width)
}

func logPanel(lines []string, width, body, scroll int) []string {
	inner := contentWidth(width)
	rows := make([]string, 0, body)
	if len(lines) == 0 {
		rows = append(rows, "还没有事件")
	} else {
		maxScroll := len(lines) - body
		if maxScroll < 0 {
			maxScroll = 0
		}
		if scroll > maxScroll {
			scroll = maxScroll
		}
		if scroll < 0 {
			scroll = 0
		}
		end := len(lines) - scroll
		start := end - body
		if start < 0 {
			start = 0
		}
		rows = append(rows, lines[start:end]...)
	}
	return panel("事件", fitRows(rows, body, inner), width)
}

func controlPanel(s Screen, width, body int) []string {
	c := s.Runtime.Control
	rows := []string{
		opLine("Hello", c.Hello),
		opLine("Auth", c.Auth),
		opLine("建会话", c.CreateSession),
		opLine("恢复", c.ResumeSession),
		opLine("心跳", c.Heartbeat),
	}
	return panel("控制", fitRows(rows, body, contentWidth(width)), width)
}

func cachePanel(s Screen, width, body int) []string {
	c := s.Status.Cache
	rows := []string{
		fmt.Sprintf("属性命中 %d    属性未命中 %d", c.AttrHits, c.AttrMisses),
		fmt.Sprintf("负缓存命中 %d    负缓存未命中 %d", c.NegativeHits, c.NegativeMisses),
		fmt.Sprintf("目录快照命中 %d    小文件命中 %d", c.DirSnapshotHits, c.SmallFileHits),
		fmt.Sprintf("预取 根 %d    热目录 %d    热文件 %d", c.RootPrefetches, c.HotDirPrefetches, c.HotFilePrefetches),
	}
	return panel("缓存", fitRows(rows, body, contentWidth(width)), width)
}

func faultPanel(s Screen, width, body int) []string {
	j := s.Runtime.Journal
	f := s.Runtime.Faults
	rows := []string{
		fmt.Sprintf("日志 %d    监视 %d    序号 %d    积压 %d", j.Events, j.Watches, j.LatestSeq, j.TotalBacklog),
		fmt.Sprintf("句柄 %d    目录游标 %d    节点 %d", s.Status.Runtime.OpenHandles, s.Status.Runtime.OpenDirCursors, s.Status.Runtime.Nodes),
		fmt.Sprintf("读超时 %d    连接重置 %d    正常结束 %d", f.SuppressedReadTimeout, f.SuppressedConnReset, f.SuppressedEOF),
		fmt.Sprintf("意外结束 %d    管道断开 %d    已记录 %d", f.SuppressedUnexpectedEOF, f.SuppressedBrokenPipe, f.Logged),
	}
	return panel("运行", fitRows(rows, body, contentWidth(width)), width)
}

func helpPanel(width int) []string {
	return panel("帮助", []string{
		"q 或 Ctrl+C    停止服务并退出",
		"1               总览",
		"2               运行计数",
		"?               打开或关闭帮助",
		"Esc             关闭帮助",
		"j / k           滚动事件",
		"",
		"认证令牌不会显示。",
		"标准错误里的服务日志收集在事件面板。",
	}, width)
}

func opLine(name string, op server.ControlOpLatencySnapshot) string {
	return fmt.Sprintf("%s  %d 次    错误 %d    最慢 %s", name, op.Count, op.Errors, formatWait(op.MaxWait))
}

func plainRow(cells []string, widths []int) string {
	var b strings.Builder
	for i, cell := range cells {
		if i > 0 {
			b.WriteString("  ")
		}
		width := 1
		if i < len(widths) {
			width = widths[i]
		}
		b.WriteString(pad(cell, width))
	}
	return b.String()
}

func sessionWidths(inner int) (id, client, state, when int) {
	id, state, when = 22, 8, 10
	client = inner - id - state - when - 6
	if client < 12 {
		id = 12
		client = inner - id - state - when - 6
	}
	if client < 1 {
		client = 1
	}
	used := id + client + state + when + 6
	if used != inner {
		client += inner - used
		if client < 1 {
			client = 1
		}
	}
	return id, client, state, when
}

func healthLabel(status string) string {
	switch status {
	case "ready":
		return "就绪"
	case "degraded":
		return "降级"
	case "not_ready", "":
		return "未就绪"
	default:
		return status
	}
}

func healthColor(status string) string {
	switch status {
	case "ready":
		return green
	case "degraded":
		return amber
	default:
		return red
	}
}

func watchLabel(health server.HealthStatus) string {
	switch health.Checks["workspace_watcher"] {
	case "ok":
		return "正常"
	case "disabled":
		return "已关闭"
	case "":
		return "未启动"
	default:
		return "异常"
	}
}

func watchColor(health server.HealthStatus) string {
	switch watchLabel(health) {
	case "正常":
		return green
	case "异常":
		return red
	default:
		return dim
	}
}

func tlsColor(enabled bool) string {
	if enabled {
		return cyan
	}
	return dim
}

func sessionLabel(state string) string {
	switch state {
	case "active":
		return "活跃"
	case "expired":
		return "已过期"
	default:
		if state == "" {
			return "-"
		}
		return state
	}
}

func sessionColor(state string) string {
	if state == "active" {
		return green
	}
	return dim
}

func paintWord(line, word, code string) string {
	if word == "" || code == "" || !strings.Contains(line, word) {
		return line
	}
	return strings.Replace(line, word, code+word+reset, 1)
}

func formatUptime(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	hours := int(d.Hours())
	minutes := int(d.Minutes()) % 60
	seconds := int(d.Seconds()) % 60
	if hours >= 24 {
		return fmt.Sprintf("%dd %02d:%02d", hours/24, hours%24, minutes)
	}
	return fmt.Sprintf("%02d:%02d:%02d", hours, minutes, seconds)
}

func formatWait(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	return fmt.Sprintf("%d ms", d.Milliseconds())
}

func blank(value string) string {
	if value == "" {
		return "-"
	}
	return value
}
