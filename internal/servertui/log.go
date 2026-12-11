package servertui

import (
	"bytes"
	"strings"
	"sync"
)

const logLimit = 80

// Log collects logger lines for the event panel.
type Log struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	lines []string
}

// NewLog returns an empty log collector.
func NewLog() *Log {
	return &Log{}
}

// Write implements io.Writer. The standard logger writes one line at a time.
func (l *Log) Write(p []byte) (int, error) {
	if l == nil {
		return len(p), nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = l.buf.Write(p)
	for {
		line, err := l.buf.ReadString('\n')
		if err != nil {
			if line != "" {
				_, _ = l.buf.WriteString(line)
			}
			break
		}
		l.lines = append(l.lines, strings.TrimRight(line, "\r\n"))
		if len(l.lines) > logLimit {
			l.lines = append([]string(nil), l.lines[len(l.lines)-logLimit:]...)
		}
	}
	return len(p), nil
}

// Lines copies the retained log lines.
func (l *Log) Lines() []string {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}
