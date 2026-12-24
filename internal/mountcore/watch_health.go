package mountcore

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// WatchHealth is the diagnostics view of directory-change delivery.
type WatchHealth struct {
	LastEventAt   string `json:"lastEventAt,omitempty"`
	LastResyncAt  string `json:"lastResyncAt,omitempty"`
	OverflowCount uint64 `json:"overflowCount"`
	JournalLag    uint64 `json:"journalLag"`
	Degraded      bool   `json:"degraded"`
	Rebuild       bool   `json:"rebuild,omitempty"`
}

type watchHealthState struct {
	mu     sync.Mutex
	health WatchHealth
	path   string
}

func (m *Mount) WatchHealth() WatchHealth {
	if m.watchHealth == nil {
		return WatchHealth{}
	}
	m.watchHealth.mu.Lock()
	defer m.watchHealth.mu.Unlock()
	return m.watchHealth.health
}

func (m *Mount) SetWatchHealthPath(path string) {
	if m.watchHealth == nil {
		m.watchHealth = &watchHealthState{}
	}
	m.watchHealth.mu.Lock()
	m.watchHealth.path = path
	m.watchHealth.mu.Unlock()
}

func (m *Mount) RecordWatchEvents(n int, latestSeq, ackedSeq uint64) {
	if m.watchHealth == nil {
		m.watchHealth = &watchHealthState{}
	}
	m.watchHealth.mu.Lock()
	defer m.watchHealth.mu.Unlock()
	if n > 0 {
		m.watchHealth.health.LastEventAt = time.Now().UTC().Format(time.RFC3339Nano)
		m.watchHealth.health.Degraded = false
		m.watchHealth.health.Rebuild = false
	}
	if latestSeq >= ackedSeq {
		m.watchHealth.health.JournalLag = latestSeq - ackedSeq
	}
	m.watchHealth.persistWatchHealthLocked()
}

func (m *Mount) RecordWatchOverflow() {
	if m.watchHealth == nil {
		m.watchHealth = &watchHealthState{}
	}
	m.watchHealth.mu.Lock()
	defer m.watchHealth.mu.Unlock()
	m.watchHealth.health.OverflowCount++
	m.watchHealth.health.Degraded = true
	m.watchHealth.health.Rebuild = true
	m.watchHealth.health.LastResyncAt = time.Now().UTC().Format(time.RFC3339Nano)
	m.watchHealth.persistWatchHealthLocked()
}

func ReadWatchHealth(path string) WatchHealth {
	if path == "" {
		return WatchHealth{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return WatchHealth{}
	}
	var health WatchHealth
	if json.Unmarshal(data, &health) != nil {
		return WatchHealth{}
	}
	return health
}

func (s *watchHealthState) persistWatchHealthLocked() {
	if s.path == "" {
		return
	}
	data, err := json.MarshalIndent(s.health, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(s.path), 0o700)
	_ = os.WriteFile(s.path, append(data, '\n'), 0o600)
}

func WatchHealthPath(writebackDir string) string {
	if writebackDir == "" {
		return ""
	}
	return filepath.Join(writebackDir, "watch-health.json")
}
