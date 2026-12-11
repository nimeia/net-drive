package servertui

import "strings"

const (
	reset = "\x1b[0m"
	dim   = "\x1b[2m"
	bold  = "\x1b[1m"
	cyan  = "\x1b[36m"
	green = "\x1b[32m"
	amber = "\x1b[33m"
	red   = "\x1b[31m"
)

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
		plain := pad(clip(stripANSI(row), inner), inner)
		if strings.Contains(row, "\x1b[") {
			plain = paintKept(row, plain)
		}
		rows[i] = plain
	}
	return rows
}

func paintKept(original, plain string) string {
	for _, word := range []struct {
		text string
		code string
	}{
		{"未就绪", red},
		{"已过期", dim},
		{"已关闭", dim},
		{"未启动", dim},
		{"降级", amber},
		{"就绪", green},
		{"活跃", green},
		{"异常", red},
		{"正常", green},
		{"启用", cyan},
		{"停用", dim},
	} {
		if strings.Contains(original, word.text) && strings.Contains(plain, word.text) {
			return strings.Replace(plain, word.text, word.code+word.text+reset, 1)
		}
	}
	return plain
}

func contentWidth(width int) int {
	inner := width - 4
	if inner < 1 {
		return 1
	}
	return inner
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
