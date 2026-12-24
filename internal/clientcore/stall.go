package clientcore

import (
	"errors"
	"time"
)

var ErrStallTimeout = errors.New("clientcore: stall timeout; remount required")

const defaultStallTimeout = 15 * time.Second

func (c *Client) BeginStall() {
	c.stallMu.Lock()
	defer c.stallMu.Unlock()
	if c.stallCh == nil {
		c.stallCh = make(chan struct{})
		c.stallBegan = time.Now()
	}
}

func (c *Client) EndStall() {
	c.stallMu.Lock()
	defer c.stallMu.Unlock()
	if c.stallCh != nil {
		close(c.stallCh)
		c.stallCh = nil
	}
}

func (c *Client) StallDuration() time.Duration {
	c.stallMu.Lock()
	defer c.stallMu.Unlock()
	if c.stallCh == nil || c.stallBegan.IsZero() {
		return 0
	}
	return time.Since(c.stallBegan)
}

func (c *Client) waitForConn(deadline time.Time) error {
	c.stallMu.Lock()
	ch := c.stallCh
	timeout := c.StallTimeout
	began := c.stallBegan
	c.stallMu.Unlock()
	if ch == nil {
		return nil
	}
	if timeout <= 0 {
		timeout = defaultStallTimeout
	}
	stallDeadline := began.Add(timeout)
	if stallDeadline.Before(deadline) {
		deadline = stallDeadline
	}
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case <-ch:
		return nil
	case <-timer.C:
		if !time.Now().Before(stallDeadline) {
			return ErrStallTimeout
		}
		return ErrNotConnected
	}
}
