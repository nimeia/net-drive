package scheduletui

import (
	"fmt"
	"strings"
	"time"

	"developer-mount/internal/schedule"
)

const (
	reset = "\x1b[0m"
	dim   = "\x1b[2m"
	bold  = "\x1b[1m"
	cyan  = "\x1b[36m"
	green = "\x1b[32m"
	amber = "\x1b[33m"
	red   = "\x1b[31m"
)

// Screen is one frame of the relay console.
type Screen struct {
	Addr    string
	Started time.Time
	Now     time.Time
	Snap    schedule.Snapshot
	Width   int
	Height  int
	Scroll  int
	Help    bool
}

// Render draws the overview, or the help panel when Help is set.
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
	if s.Width < 56 || s.Height < 16 {
		lines = compactLines(s, cols)
	} else if s.Help {
		lines = []string{headerLine(s, cols), statsLine(s.Snap, cols)}
		lines = append(lines, helpPanel(cols)...)
		lines = append(lines, footerLine(cols))
	} else {
		lines = []string{headerLine(s, cols), statsLine(s.Snap, cols)}
		body := rows - 4
		if body < 1 {
			body = 1
		}
		wsBody, sessBody, eventBody := splitBody(body, len(s.Snap.Workspaces), len(s.Snap.Sessions))
		lines = append(lines, workspacePanel(s.Snap.Workspaces, cols, wsBody)...)
		lines = append(lines, sessionPanel(s.Snap.Sessions, cols, sessBody)...)
		lines = append(lines, eventPanel(s.Snap.Events, cols, eventBody, s.Scroll)...)
		lines = append(lines, footerLine(cols))
	}
	return finish(lines, cols, rows)
}

// ApplyKey updates scroll and help. It reports whether the operator asked to quit.
func ApplyKey(s *Screen, key string) bool {
	switch key {
	case "q", "Q", "ctrl-c":
		return true
	case "?":
		s.Help = !s.Help
	case "esc":
		s.Help = false
	case "up", "k":
		s.Scroll++
	case "down", "j":
		if s.Scroll > 0 {
			s.Scroll--
		}
	case "home", "g":
		s.Scroll = len(s.Snap.Events)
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

func compactLines(s Screen, cols int) []string {
	return []string{
		headerLine(s, cols),
		pad("窗口太小，请拉大终端。", cols),
		footerLine(cols),
	}
}

func splitBody(budget, workspaces, sessions int) (wsBody, sessBody, eventBody int) {
	wsBody = workspaces + 1
	if workspaces == 0 {
		wsBody = 2
	}
	if wsBody > 5 {
		wsBody = 5
	}
	sessBody = sessions + 1
	if sessions == 0 {
		sessBody = 2
	}
	if sessBody > 6 {
		sessBody = 6
	}
	eventBody = budget - (wsBody + 2) - (sessBody + 2) - 2
	for eventBody < 3 && (sessBody > 2 || wsBody > 2) {
		if sessBody > 2 {
			sessBody--
		} else if wsBody > 2 {
			wsBody--
		}
		eventBody = budget - (wsBody + 2) - (sessBody + 2) - 2
	}
	if eventBody < 1 {
		eventBody = 1
	}
	return wsBody, sessBody, eventBody
}

func headerLine(s Screen, cols int) string {
	left := "Developer Mount 中继"
	right := s.Addr
	if !s.Started.IsZero() && !s.Now.IsZero() {
		right = strings.TrimSpace(s.Addr + "  " + formatUptime(s.Now.Sub(s.Started)))
	}
	gap := cols - displayWidth(left) - displayWidth(right)
	if gap < 1 {
		return pad(clip(left+"  "+s.Addr, cols), cols)
	}
	return cyan + bold + left + reset + strings.Repeat(" ", gap) + right
}

func statsLine(snap schedule.Snapshot, cols int) string {
	splicing := 0
	for _, session := range snap.Sessions {
		if session.Phase == "splicing" {
			splicing++
		}
	}
	text := fmt.Sprintf("工作区 %d  通路 %d  转发中 %d  中继 %s",
		len(snap.Workspaces), len(snap.Sessions), splicing, formatBytes(snap.RelayBytes))
	limits := snap.Relay.Limits
	if limits.MaxSessions > 0 || limits.MaxPerWorkspace > 0 {
		text += fmt.Sprintf("  占用 %d", snap.Relay.InUse)
		if limits.MaxSessions > 0 {
			text += fmt.Sprintf("/%d", limits.MaxSessions)
		}
		if limits.MaxPerWorkspace > 0 {
			text += fmt.Sprintf("  每区上限 %d", limits.MaxPerWorkspace)
		}
		if snap.Relay.Rejected > 0 {
			text += fmt.Sprintf("  拒绝 %d", snap.Relay.Rejected)
		}
	}
	if limits.BytesPerSecond > 0 {
		text += "  限速 " + formatBytes(limits.BytesPerSecond) + "/s"
	}
	return pad(clip(text, cols), cols)
}

func footerLine(cols int) string {
	return dim + pad(clip("q 退出    ? 帮助    j/k 滚动事件    g/G 事件首尾", cols), cols) + reset
}

func workspacePanel(items []schedule.WorkspaceInfo, width, body int) []string {
	inner := contentWidth(width)
	idW, stateW, whenW, addrW := workspaceWidths(inner)
	rows := []string{plainRow([]string{"标识", "状态", "时间", "地址"}, []int{idW, stateW, whenW, addrW})}
	if len(items) == 0 {
		rows = append(rows, "还没有工作区注册")
	}
	limit := body - 1
	if limit < 0 {
		limit = 0
	}
	if len(items) > limit {
		items = items[:limit]
	}
	for _, item := range items {
		when := "-"
		if !item.Since.IsZero() {
			when = item.Since.Format("15:04:05")
		}
		state := item.State
		if state == "online" {
			state = "在线"
		}
		rows = append(rows, colorStatus(plainRow(
			[]string{item.ID, state, when, endpointText(item.TCP, item.UDP)},
			[]int{idW, stateW, whenW, addrW},
		)))
	}
	return panel("工作区", fitRows(rows, body, inner), width)
}

func sessionPanel(items []schedule.SessionInfo, width, body int) []string {
	inner := contentWidth(width)
	ticketW, idW, phaseW, viaW, whenW, addrW := sessionWidths(inner)
	rows := []string{plainRow([]string{"票据", "工作区", "路径", "方式", "时间", "对端"}, []int{ticketW, idW, phaseW, viaW, whenW, addrW})}
	if len(items) == 0 {
		rows = append(rows, "还没有客户端接入")
	}
	limit := body - 1
	if limit < 0 {
		limit = 0
	}
	start := 0
	if len(items) > limit {
		start = len(items) - limit
	}
	for _, item := range items[start:] {
		when := "-"
		if !item.Opened.IsZero() {
			when = item.Opened.Format("15:04:05")
		}
		via := item.Via
		if via == "" {
			via = "-"
		}
		addr := item.Addr
		if addr == "" {
			addr = "-"
		}
		rows = append(rows, colorStatus(plainRow(
			[]string{shortTicket(item.Ticket), item.WorkspaceID, phaseLabel(item.Phase, item.Via), via, when, addr},
			[]int{ticketW, idW, phaseW, viaW, whenW, addrW},
		)))
	}
	return panel("通路", fitRows(rows, body, inner), width)
}

func eventPanel(events []schedule.Event, width, body, scroll int) []string {
	inner := contentWidth(width)
	rows := visibleEvents(events, body, scroll, inner)
	return panel("事件", rows, width)
}

func helpPanel(width int) []string {
	return panel("帮助", []string{
		"q 或 Ctrl+C    停止中继并退出",
		"?               打开或关闭帮助",
		"Esc             关闭帮助",
		"j / k           滚动事件",
		"g / G           事件顶部或底部",
		"",
		"直连建立后，挂载流量不经过中继。",
		"这里的中继字节只统计本进程转发的负载。",
		"中继占用含等待配对的连接，限速由所有中继双向共享。",
		"注册凭据不会显示。",
	}, width)
}

func visibleEvents(events []schedule.Event, body, scroll, inner int) []string {
	if body < 1 {
		body = 1
	}
	if len(events) == 0 {
		return fitRows([]string{"还没有事件"}, body, inner)
	}
	maxScroll := len(events) - body
	if maxScroll < 0 {
		maxScroll = 0
	}
	if scroll > maxScroll {
		scroll = maxScroll
	}
	if scroll < 0 {
		scroll = 0
	}
	end := len(events) - scroll
	start := end - body
	if start < 0 {
		start = 0
	}
	rows := make([]string, 0, body)
	for _, ev := range events[start:end] {
		rows = append(rows, colorStatus(clip(formatEvent(ev), inner)))
	}
	for len(rows) < body {
		rows = append([]string{pad("", inner)}, rows...)
	}
	return rows
}

func formatEvent(ev schedule.Event) string {
	clock := "--:--:--"
	if !ev.At.IsZero() {
		clock = ev.At.Format("15:04:05")
	}
	switch ev.Kind {
	case "register":
		return clock + "  " + ev.WorkspaceID + " 注册上线"
	case "reject":
		return clock + "  " + ev.WorkspaceID + " 注册被拒绝 " + rejectText(ev.Detail)
	case "attach":
		return clock + "  客户端接入 " + ev.WorkspaceID
	case "miss":
		return clock + "  接入失败 " + ev.WorkspaceID + " 不在线"
	case "capacity":
		return clock + "  接入失败 " + ev.WorkspaceID + " 中继连接数已达上限"
	case "decide":
		return clock + "  " + ev.WorkspaceID + " 选择" + decideLabel(ev.Path, ev.Via)
	case "splice":
		return clock + "  " + ev.WorkspaceID + " 开始中继转发"
	case "end":
		return clock + "  " + ev.WorkspaceID + " 中继转发结束"
	default:
		if ev.Detail != "" {
			return clock + "  " + ev.Detail
		}
		return clock + "  " + ev.Kind
	}
}

func rejectText(detail string) string {
	switch detail {
	case "", "credential rejected":
		return "凭据不正确"
	case "workspace id and credential are required":
		return "缺少标识或凭据"
	default:
		return detail
	}
}

func decideLabel(path, via string) string {
	switch path {
	case "peer":
		if via == "udp" {
			return "直连 UDP"
		}
		if via == "tcp" {
			return "直连 TCP"
		}
		return "直连"
	case "relay":
		return "中继"
	default:
		if path == "" {
			return "通路"
		}
		return path
	}
}

func phaseLabel(phase, via string) string {
	switch phase {
	case "peer":
		if via == "udp" {
			return "直连 UDP"
		}
		if via == "tcp" {
			return "直连 TCP"
		}
		return "直连"
	case "relay":
		return "等待转发"
	case "splicing":
		return "转发中"
	case "closed":
		return "已结束"
	default:
		return "等待选择"
	}
}

func panel(title string, body []string, width int) []string {
	if width < 4 {
		width = 4
	}
	maxTitle := width - 5
	if maxTitle < 1 {
		maxTitle = 1
	}
	title = clip(title, maxTitle)
	dashes := width - displayWidth(title) - 4
	if dashes < 1 {
		dashes = 1
	}
	top := dim + "┌ " + reset + bold + title + reset + dim + " " + strings.Repeat("─", dashes) + "┐" + reset
	bottom := dim + "└" + strings.Repeat("─", width-2) + "┘" + reset
	lines := []string{top}
	inner := contentWidth(width)
	for _, row := range body {
		plain := stripANSI(row)
		if displayWidth(plain) != inner {
			row = pad(clip(plain, inner), inner)
		}
		lines = append(lines, dim+"│ "+reset+row+dim+" │"+reset)
	}
	lines = append(lines, bottom)
	return lines
}

func fitRows(rows []string, body, inner int) []string {
	if body < 1 {
		body = 1
	}
	if len(rows) > body {
		rows = rows[:body]
	}
	for len(rows) < body {
		rows = append(rows, "")
	}
	for i, row := range rows {
		rows[i] = pad(clip(stripANSI(row), inner), inner)
		if strings.Contains(row, "\x1b[") {
			rows[i] = colorStatus(rows[i])
		}
	}
	return rows
}

func contentWidth(width int) int {
	inner := width - 4
	if inner < 1 {
		return 1
	}
	return inner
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

func workspaceWidths(inner int) (id, state, when, addr int) {
	state, when = 8, 10
	id = 18
	addr = inner - id - state - when - 6
	if addr < 12 && id > 12 {
		id -= 12 - addr
		if id < 12 {
			id = 12
		}
		addr = inner - id - state - when - 6
	}
	if addr < 1 {
		addr = 1
	}
	return id, state, when, addr
}

func sessionWidths(inner int) (ticket, id, phase, via, when, addr int) {
	ticket, phase, via, when = 10, 10, 6, 10
	id = 18
	addr = inner - ticket - id - phase - via - when - 10
	if addr < 8 && id > 10 {
		id -= 8 - addr
		if id < 10 {
			id = 10
		}
		addr = inner - ticket - id - phase - via - when - 10
	}
	if addr < 1 {
		addr = 1
	}
	return ticket, id, phase, via, when, addr
}

func endpointText(tcp, udp []string) string {
	parts := make([]string, 0, 2)
	if text := listAddrs("tcp", tcp); text != "" {
		parts = append(parts, text)
	}
	if text := listAddrs("udp", udp); text != "" {
		parts = append(parts, text)
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, "  ")
}

func listAddrs(kind string, addrs []string) string {
	if len(addrs) == 0 {
		return ""
	}
	text := kind + " " + addrs[0]
	if len(addrs) > 1 {
		text += fmt.Sprintf(" +%d", len(addrs)-1)
	}
	return text
}

func shortTicket(ticket string) string {
	if ticket == "" {
		return "-"
	}
	if len(ticket) > 8 {
		return ticket[:8]
	}
	return ticket
}

func formatBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	value := float64(n)
	suffixes := []string{"KB", "MB", "GB", "TB"}
	for i, suffix := range suffixes {
		value /= 1024
		if value < 1024 || i == len(suffixes)-1 {
			return fmt.Sprintf("%.1f %s", value, suffix)
		}
	}
	return fmt.Sprintf("%d B", n)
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

func colorStatus(line string) string {
	replacements := []struct {
		word string
		code string
	}{
		{"注册被拒绝", red},
		{"接入失败", red},
		{"等待转发", amber},
		{"等待选择", dim},
		{"转发中", amber},
		{"已结束", dim},
		{"直连 UDP", cyan},
		{"直连 TCP", cyan},
		{"直连", cyan},
		{"在线", green},
	}
	for _, item := range replacements {
		if strings.Contains(line, item.word) {
			return strings.Replace(line, item.word, item.code+item.word+reset, 1)
		}
	}
	return line
}

func finish(lines []string, cols, rows int) string {
	limit := rows - 1
	if limit < 1 {
		limit = 1
	}
	if len(lines) > limit {
		lines = lines[:limit]
	}
	for len(lines) < limit {
		lines = append(lines, "")
	}
	for i, line := range lines {
		lines[i] = fitWidth(line, cols)
	}
	return strings.Join(lines, "\r\n")
}

func fitWidth(line string, cols int) string {
	plainWidth := displayWidth(line)
	if plainWidth == cols {
		return line
	}
	if plainWidth < cols {
		return line + strings.Repeat(" ", cols-plainWidth)
	}
	return clip(stripANSI(line), cols)
}

func pad(s string, width int) string {
	if width <= 0 {
		return ""
	}
	s = clip(s, width)
	gap := width - displayWidth(s)
	if gap <= 0 {
		return s
	}
	return s + strings.Repeat(" ", gap)
}

func clip(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if displayWidth(s) <= width {
		return s
	}
	if width <= 3 {
		return cut(s, width)
	}
	return cut(s, width-3) + "..."
}

func cut(s string, width int) string {
	var b strings.Builder
	used := 0
	for _, r := range stripANSI(s) {
		w := runeWidth(r)
		if used+w > width {
			break
		}
		b.WriteRune(r)
		used += w
	}
	return b.String()
}

func displayWidth(s string) int {
	width := 0
	for _, r := range stripANSI(s) {
		width += runeWidth(r)
	}
	return width
}

func runeWidth(r rune) int {
	if r < 32 || r == 0x7f {
		return 0
	}
	if r < 0x1100 {
		return 1
	}
	if (r >= 0x1100 && r <= 0x115F) ||
		(r >= 0x2E80 && r <= 0xA4CF) ||
		(r >= 0xAC00 && r <= 0xD7A3) ||
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0xFE10 && r <= 0xFE19) ||
		(r >= 0xFE30 && r <= 0xFE6F) ||
		(r >= 0xFF01 && r <= 0xFF60) ||
		(r >= 0xFFE0 && r <= 0xFFE6) {
		return 2
	}
	return 1
}

func stripANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			i += 2
			for i < len(s) && ((s[i] >= '0' && s[i] <= '9') || s[i] == ';') {
				i++
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
