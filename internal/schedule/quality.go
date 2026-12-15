package schedule

import (
	"slices"
	"sync"
	"time"
)

// RouteQuality describes the most recently connected active stream, or the
// last selected route if idle. Bytes and event counters span the lifetime of
// the local endpoint. No addresses, tickets or mount data are included.
type RouteQuality struct {
	Path                string       `json:"path"`
	Via                 string       `json:"via"`
	SetupMS             int64        `json:"setupMs"`
	Active              int          `json:"active"`
	UploadBytes         int64        `json:"uploadBytes"`
	DownloadBytes       int64        `json:"downloadBytes"`
	UploadBytesPerSec   int64        `json:"uploadBytesPerSec"`
	DownloadBytesPerSec int64        `json:"downloadBytesPerSec"`
	Switches            uint64       `json:"switches"`
	DirectFailures      uint64       `json:"directFailures"`
	RetryAfterMS        int64        `json:"retryAfterMs"`
	Reason              string       `json:"reason,omitempty"`
	UDP                 *UDPQuality  `json:"udp,omitempty"`
	History             []RouteEvent `json:"history,omitempty"`
}

// Quality reads local measurements without making any network requests.
func (e *Endpoint) Quality() RouteQuality {
	if e == nil || e.routes == nil {
		return RouteQuality{}
	}
	m := e.routes
	m.mu.Lock()
	defer m.mu.Unlock()
	q := m.last
	q.History = slices.Clone(q.History)
	q.Active = len(m.active)
	if q.Active > 0 {
		q.UploadBytesPerSec, q.DownloadBytesPerSec = m.rates.read(time.Now())
		current := m.active[q.Active-1]
		q.Path, q.Via = current.path, current.via
		q.SetupMS = current.setup.Milliseconds()
		if stream, ok := current.conn.(*udpStream); ok {
			udp := stream.quality()
			q.UDP = &udp
		}
	}
	q.RetryAfterMS = max(0, time.Until(m.policy.until).Milliseconds())
	if q.RetryAfterMS > 0 {
		q.Reason = m.policy.reason
	}
	return q
}

type routeState struct {
	mu     sync.Mutex
	policy directPolicy
	last   RouteQuality
	active []*route
	rates  routeRates
}

const (
	directCooldown = 30 * time.Second
	maxCooldown    = 2 * time.Minute
)

// One endpoint shares its direct-path cooldown across all local connections.
// After expiry only one dial tests direct reachability. Other dials can use
// the relay immediately instead of lining up behind that test.
type directPolicy struct {
	until   time.Time
	delay   time.Duration
	reason  string
	testing bool
}

type routePlan struct {
	retryAt   time.Time
	relayOnly bool
	trial     bool
}

func (m *routeState) plan() routePlan {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := &m.policy
	if p.until.IsZero() {
		return routePlan{}
	}
	if p.testing || time.Now().Before(p.until) {
		return routePlan{retryAt: p.until, relayOnly: true}
	}
	p.testing = true
	return routePlan{retryAt: p.until, trial: true}
}

func (p *directPolicy) deferDirect(now time.Time, reason string) bool {
	if now.Before(p.until) {
		return false // concurrent failures belong to the same outage
	}
	p.delay = min(max(directCooldown, 2*p.delay), maxCooldown)
	p.until, p.reason = now.Add(p.delay), reason
	return true
}

// If the preferred relay itself failed, allow a fresh direct trial. A late
// failure on an older relay cannot cancel a newer cooldown.
func (p *directPolicy) relayFailed(retryAt time.Time) {
	if retryAt == p.until && time.Now().Before(p.until) {
		p.until = time.Now()
	}
}

func (m *routeState) selected(r *route, plan routePlan) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if plan.trial {
		m.policy.testing = false
	}
	event := RouteEvent{At: now, Kind: "selected", Via: r.via, SetupMS: r.setup.Milliseconds()}
	r.retryAt = plan.retryAt
	if r.missed {
		m.last.DirectFailures++
		m.policy.deferDirect(now, "direct_unavailable")
		r.retryAt = m.policy.until
		event.Reason = "direct_unavailable"
	} else if plan.relayOnly && plan.retryAt == m.policy.until {
		event.Reason = m.policy.reason
	} else if plan.trial && plan.retryAt == m.policy.until {
		m.policy = directPolicy{}
	}
	if m.last.Via != "" && m.last.Via != r.via {
		m.last.Switches++
		event.Kind, event.From = "switched", m.last.Via
	}
	m.record(event)
	m.last.Path, m.last.Via = r.path, r.via
	m.last.SetupMS = r.setup.Milliseconds()
}

func (m *routeState) failedSetup(plan routePlan, elapsed time.Duration, err error) {
	reason := FailureReason(err)
	m.mu.Lock()
	defer m.mu.Unlock()
	if plan.trial {
		m.policy.testing = false
	}
	if plan.relayOnly {
		m.policy.relayFailed(plan.retryAt)
	}
	if reason != "canceled" {
		m.record(RouteEvent{At: time.Now(), Kind: "failed", Reason: reason, SetupMS: elapsed.Milliseconds()})
	}
}

func (m *routeState) failed(r *route) {
	m.mu.Lock()
	defer m.mu.Unlock()
	event := RouteEvent{At: time.Now(), Kind: "disconnected", Via: r.via}
	if r.path == "peer" {
		m.last.DirectFailures++
		event.Reason = "direct_disconnected"
		m.policy.deferDirect(event.At, event.Reason)
	} else {
		m.policy.relayFailed(r.retryAt)
		event.Reason = "relay_disconnected"
	}
	m.record(event)
}

func (m *routeState) start(r *route) {
	m.mu.Lock()
	m.active = append(m.active, r)
	m.mu.Unlock()
}

func (m *routeState) stop(r *route) {
	m.mu.Lock()
	i := slices.Index(m.active, r)
	m.active = slices.Delete(m.active, i, i+1)
	if len(m.active) == 0 {
		m.rates = routeRates{}
	}
	m.mu.Unlock()
}

// A burst or an isolated slow ACK should not divert the next connection.
// Sample after completed writes, requiring two consecutive batches of at
// least 64 original packets with one retry per five originals or worse.
type retrySamples struct {
	sent, retries uint64
	high          bool
}

func (s *retrySamples) sustained(q UDPQuality) bool {
	sent := q.SentPackets - s.sent
	if sent < 64 {
		return false
	}
	high := (q.Retransmits-s.retries)*5 >= sent
	trigger := high && s.high
	s.high, s.sent, s.retries = high, q.SentPackets, q.Retransmits
	return trigger
}

func (m *routeState) observe(s *retrySamples, udp *udpStream) {
	if s.sustained(udp.quality()) {
		m.mu.Lock()
		if now := time.Now(); m.policy.deferDirect(now, "udp_retransmits") {
			m.record(RouteEvent{At: now, Kind: "degraded", Via: "udp", Reason: "udp_retransmits"})
		}
		m.mu.Unlock()
	}
}
