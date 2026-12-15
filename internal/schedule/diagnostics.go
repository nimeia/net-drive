package schedule

import (
	"context"
	"errors"
	"io"
	"net"
	"time"
)

// RouteEvent records a selection, change between successive selections,
// upstream disconnect, failed setup or a new cooldown due to UDP retries.
// Only local path names and fixed reason codes are safe to export.
type RouteEvent struct {
	At      time.Time `json:"at"`
	Kind    string    `json:"kind"`
	From    string    `json:"from,omitempty"`
	Via     string    `json:"via,omitempty"`
	Reason  string    `json:"reason,omitempty"`
	SetupMS int64     `json:"setupMs,omitempty"`
}

const routeHistoryLimit = 24

// Called under routeState.mu. Recording at the routing decision preserves
// transitions which start and end between two status polls.
func (m *routeState) record(event RouteEvent) {
	history := m.last.History
	if len(history) == routeHistoryLimit {
		copy(history, history[1:])
		history = history[:len(history)-1]
	}
	m.last.History = append(history, event)
}

// FailureReason classifies an endpoint setup error for diagnostics. Never
// include an address, ticket or untrusted scheduler response in the result.
func FailureReason(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	var network net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &network) && network.Timeout()) {
		return "setup_timeout"
	}
	// The protocol carries fixed failure messages. Match the entire message
	// even when the caller has wrapped it in a localized explanation.
	for cause := err; cause != nil; cause = errors.Unwrap(cause) {
		switch cause.Error() {
		case "workspace offline":
			return "workspace_offline"
		case "relay capacity reached":
			return "relay_capacity"
		case "workspace bridge unavailable", "workspace relay unavailable", "workspace not ready":
			return "workspace_unavailable"
		case "workspace readiness timeout", "route expired":
			return "setup_timeout"
		}
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "listen" {
		return "setup_failed"
	}
	if network != nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) {
		return "scheduler_unreachable"
	}
	return "setup_failed"
}

// Average the last four seconds in half-second buckets. The first window is
// padded with zeros. Reading a snapshot never resets counters or starts timers.
const (
	rateWindow = 4 * time.Second
	rateStep   = 500 * time.Millisecond
	rateSlots  = int64(rateWindow / rateStep)
)

type rateBucket struct {
	step, up, down int64
}

type routeRates struct {
	start time.Time
	slots [rateSlots]rateBucket
}

func (m *routeState) transferred(up, down int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.last.UploadBytes += up
	m.last.DownloadBytes += down
	now := time.Now()
	r := &m.rates
	if r.start.IsZero() {
		r.start = now
	}
	step := int64(now.Sub(r.start) / rateStep)
	b := &r.slots[step%rateSlots]
	if b.step != step {
		*b = rateBucket{step: step}
	}
	b.up += up
	b.down += down
}

func (r *routeRates) read(now time.Time) (int64, int64) {
	if r.start.IsZero() {
		return 0, 0
	}
	var up, down int64
	step := int64(now.Sub(r.start) / rateStep)
	for _, b := range r.slots {
		if step-b.step < rateSlots {
			up += b.up
			down += b.down
		}
	}
	const seconds = int64(rateWindow / time.Second)
	return up / seconds, down / seconds
}
