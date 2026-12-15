package desktop

import (
	"errors"
	"net"
	"time"

	"developer-mount/internal/schedule"
)

// ConnectionFailure deliberately excludes error strings and connection
// settings. Only application-defined codes cross the diagnostics boundary.
type ConnectionFailure struct {
	At      string                `json:"at"`
	Stage   string                `json:"stage"`
	Reason  string                `json:"reason"`
	History []schedule.RouteEvent `json:"history,omitempty"`
}

func newFailure(stage, reason string) *ConnectionFailure {
	return &ConnectionFailure{At: formatTime(time.Now()), Stage: stage, Reason: reason}
}

func (result CheckResult) failed(stage, reason string, err error) (CheckResult, error) {
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		reason = "setup_timeout"
	}
	result.failure = newFailure(stage, reason)
	result.Message = err.Error()
	return result, err
}

// A new operation invalidates older checks, including checks made without
// a scheduler. A check while mounted must not change the active diagnosis.
func (m *Manager) finishCheck(attempt uint64, failure *ConnectionFailure, checked *scheduledCheck) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.attempt != attempt || m.cmd != nil {
		return
	}
	m.checked = checked
	m.failure = failure
	m.lastError = ""
	if m.state == "error" {
		m.state = "unmounted"
	}
}

func (m *Manager) mountFailure(attempt uint64, failure *ConnectionFailure, err error) (MountStatus, error) {
	m.finishCheck(attempt, failure, nil)
	return m.Status(), err
}
