package clientcore

import (
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// A queued request has sent no bytes. Timing it out must not invalidate the
// connection or interfere with the request that currently owns the stream.
var ErrRequestQueueTimeout = fmt.Errorf("waiting for request slot: %w", os.ErrDeadlineExceeded)

type RequestQueueStats struct {
	Waits    uint64
	Timeouts uint64
	WaitTime time.Duration
	MaxWait  time.Duration
}

type requestGate struct {
	once                            sync.Once
	slot                            chan struct{}
	waits, timeouts, total, longest atomic.Uint64
}

func (g *requestGate) init() { g.slot = make(chan struct{}, 1) }

func (g *requestGate) Lock() {
	g.once.Do(g.init)
	g.slot <- struct{}{}
}

func (g *requestGate) Unlock() { <-g.slot }

func (g *requestGate) lockUntil(deadline time.Time) bool {
	g.once.Do(g.init)
	select {
	case g.slot <- struct{}{}:
		if time.Now().Before(deadline) {
			return true
		}
		g.Unlock()
		g.timeouts.Add(1)
		return false
	default:
	}
	start := time.Now()
	g.waits.Add(1)
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	defer func() {
		elapsed := uint64(time.Since(start))
		g.total.Add(elapsed)
		for old := g.longest.Load(); old < elapsed; old = g.longest.Load() {
			if g.longest.CompareAndSwap(old, elapsed) {
				break
			}
		}
	}()
	select {
	case g.slot <- struct{}{}:
		if time.Now().Before(deadline) {
			return true
		}
		g.Unlock()
	case <-timer.C:
	}
	g.timeouts.Add(1)
	return false
}

func (c *Client) RequestQueueStats() RequestQueueStats {
	g := &c.reqMu
	return RequestQueueStats{Waits: g.waits.Load(), Timeouts: g.timeouts.Load(), WaitTime: time.Duration(g.total.Load()), MaxWait: time.Duration(g.longest.Load())}
}
