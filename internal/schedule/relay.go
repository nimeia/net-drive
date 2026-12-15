package schedule

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

// RelayLimits apply only to forwarded payloads. Zero leaves a limit disabled.
// Both directions of every relay share the same bandwidth budget.
type RelayLimits struct {
	MaxSessions     int
	MaxPerWorkspace int
	BytesPerSecond  int64
}

type RelayStats struct {
	Limits   RelayLimits
	InUse    int // includes reservations waiting for the second side to join
	Rejected uint64
}

func NewServiceWithRelayLimits(limits RelayLimits) (*Service, error) {
	if limits.MaxSessions < 0 || limits.MaxPerWorkspace < 0 || limits.BytesPerSecond < 0 {
		return nil, errors.New("relay limits must be non-negative")
	}
	s := NewService()
	s.relays.stats.Limits = limits
	if limits.MaxPerWorkspace != 0 {
		s.relays.byWorkspace = make(map[string]int)
	}
	if limits.BytesPerSecond != 0 {
		s.relays.bandwidth = newRelayBandwidth(limits.BytesPerSecond)
	}
	return s, nil
}

type relayPool struct {
	mu          sync.Mutex
	stats       RelayStats
	byWorkspace map[string]int
	bandwidth   *relayBandwidth
}

func (p *relayPool) reserve(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	limits := p.stats.Limits
	if (limits.MaxSessions > 0 && p.stats.InUse >= limits.MaxSessions) ||
		(limits.MaxPerWorkspace > 0 && p.byWorkspace[id] >= limits.MaxPerWorkspace) {
		p.stats.Rejected++
		return false
	}
	p.stats.InUse++
	if p.byWorkspace != nil {
		p.byWorkspace[id]++
	}
	return true
}

func (p *relayPool) release(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stats.InUse--
	if p.byWorkspace != nil {
		p.byWorkspace[id]--
		if p.byWorkspace[id] == 0 {
			delete(p.byWorkspace, id)
		}
	}
}

func (p *relayPool) snapshot() RelayStats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stats
}

// Writers take turns reserving at most one short chunk. An idle relay
// consumes no turns. The turn is released before the socket write so a
// stalled receiver cannot block traffic to another workspace.
type relayBandwidth struct {
	turn    chan struct{}
	rate    int64
	quantum int
	burst   time.Duration
	next    time.Time // completion time of the last grant, guarded by turn
}

func newRelayBandwidth(rate int64) *relayBandwidth {
	return &relayBandwidth{
		turn:    make(chan struct{}, 1),
		rate:    rate,
		quantum: int(min(relayBufferSize, max(1, rate/100))),
		burst:   max(20*time.Millisecond, time.Duration(1+(int64(time.Second)-1)/rate)),
	}
}

// Limit accumulated idle credit to 20 ms (at least one byte). Commit a
// reservation only after waiting so cancellation never leaves future debt.
func (b *relayBandwidth) wait(ctx context.Context, n int) error {
	select {
	case b.turn <- struct{}{}:
		defer func() { <-b.turn }()
	case <-ctx.Done():
		return ctx.Err()
	}
	now := time.Now()
	start := now.Add(-b.burst)
	if b.next.After(start) {
		start = b.next
	}
	cost := time.Duration(1 + (int64(n)*int64(time.Second)-1)/b.rate)
	next := start.Add(cost)
	if wait := next.Sub(now); wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	b.next = next
	return nil
}

type relaySide struct {
	conn   net.Conn
	reader *bufio.Reader
	peeked chan struct{}
}

// A relay has exactly one reader. Let the first side finish checking for
// an early EOF before reading its buffered data. Writes remain independent.
func (r *relaySide) Read(p []byte) (int, error) {
	if r.peeked != nil {
		<-r.peeked
		r.peeked = nil
	}
	return r.reader.Read(p)
}

func (r *relaySide) Write(p []byte) (int, error) { return r.conn.Write(p) }
func (r *relaySide) Close() error                { return r.conn.Close() }

type pacedRelay struct {
	io.ReadWriteCloser
	ctx    context.Context
	cancel context.CancelFunc
	limit  *relayBandwidth
	add    func(int)
}

func (r *pacedRelay) Close() error {
	r.cancel() // wake a pending bandwidth wait in the other direction
	return r.ReadWriteCloser.Close()
}

func (r *pacedRelay) Write(data []byte) (int, error) {
	total := 0
	for len(data) > 0 {
		n := min(len(data), r.limit.quantum)
		if err := r.limit.wait(r.ctx, n); err != nil {
			return total, err
		}
		written, err := r.ReadWriteCloser.Write(data[:n])
		r.add(written)
		total += written
		if err != nil {
			return total, err
		}
		if written != n {
			return total, io.ErrShortWrite
		}
		data = data[n:]
	}
	return total, nil
}

func (s *Service) spliceRelay(ctx context.Context, client, workspace io.ReadWriteCloser) {
	limit := s.relays.bandwidth
	if limit == nil {
		spliceContext(ctx, client, workspace, s.addRelay, s.addRelay, nil)
		return
	}
	flow, cancel := context.WithCancel(ctx)
	defer cancel()
	wrap := func(c io.ReadWriteCloser) *pacedRelay {
		return &pacedRelay{ReadWriteCloser: c, ctx: flow, cancel: cancel, limit: limit, add: s.addRelay}
	}
	spliceContext(ctx, wrap(client), wrap(workspace), nil, nil, nil)
}
