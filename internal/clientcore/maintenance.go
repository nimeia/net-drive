package clientcore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"time"

	"developer-mount/internal/protocol"
)

type RecoveryReport struct {
	SessionID  uint64
	Handles    []protocol.RecoverHandleResult
	Nodes      []protocol.RevalidateEntry
	Watches    []protocol.ResubscribeResult
	DirCursors []protocol.RecoverDirCursorResult
	Recreated  bool
}

type MaintenanceOptions struct {
	AuthToken string
	// RetryDelay is the initial wait after an unsuccessful recovery attempt.
	RetryDelay time.Duration
	// StallTimeout keeps the volume online while I/O queues during reconnect.
	// Past this threshold MaintainSession returns ErrStallTimeout.
	StallTimeout time.Duration
	OnRecovered  func(RecoveryReport) error
	OnStall      func(time.Duration)
}

func (c *Client) MaintainSession(ctx context.Context, opts MaintenanceOptions) error {
	if opts.AuthToken == "" {
		return fmt.Errorf("maintenance auth token is required")
	}
	if opts.RetryDelay <= 0 {
		opts.RetryDelay = time.Second
	}
	if opts.StallTimeout <= 0 {
		opts.StallTimeout = defaultStallTimeout
	}
	c.StallTimeout = opts.StallTimeout
	for {
		interval := c.heartbeatInterval()
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-c.disconnected:
			timer.Stop()
		case <-timer.C:
		}
		if _, err := c.Heartbeat(); err == nil || errors.Is(err, ErrRequestQueueTimeout) {
			continue
		}
		c.BeginStall()
		stallCtx, cancel := context.WithTimeout(ctx, opts.StallTimeout)
		report, err := c.reconnectAndRecover(stallCtx, opts.AuthToken, opts.RetryDelay)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				c.EndStall()
				return nil
			}
			if errors.Is(err, context.DeadlineExceeded) || stallCtx.Err() == context.DeadlineExceeded {
				if opts.OnStall != nil {
					opts.OnStall(c.StallDuration())
				}
				return ErrStallTimeout
			}
			return err
		}
		c.EndStall()
		if opts.OnStall != nil {
			opts.OnStall(0)
		}
		if ctx.Err() != nil {
			return nil
		}
		if opts.OnRecovered != nil {
			if err := opts.OnRecovered(report); err != nil {
				return err
			}
		}
	}
}

func (c *Client) heartbeatInterval() time.Duration {
	c.stateMu.RLock()
	lease := time.Duration(c.state.LeaseSeconds) * time.Second
	c.stateMu.RUnlock()
	if lease <= 0 {
		lease = 30 * time.Second
	}
	interval := lease / 3
	if interval < time.Second {
		return time.Second
	}
	return interval
}

func (c *Client) reconnectAndRecover(ctx context.Context, token string, retryDelay time.Duration) (RecoveryReport, error) {
	// Keep the public connection unavailable while handshaking and recovering.
	// Watches and filesystem calls must never use a partially restored session.
	_ = c.Close()
	snapshot := c.SnapshotRecoveryState()
	c.stateMu.RLock()
	lease := c.state.LeaseSeconds
	c.stateMu.RUnlock()
	delay := retryDelay
	maxDelay := min(5*time.Second, c.heartbeatInterval())
	for ctx.Err() == nil {
		next := New(c.Addr)
		next.Dial, next.TLSConfig = c.Dial, c.TLSConfig
		next.DialTimeout, next.RequestTimeout = c.DialTimeout, c.RequestTimeout
		next.RootNodeID = c.RootNodeID
		next.ExtraIgnoreDirs = append([]string(nil), c.ExtraIgnoreDirs...)
		next.nextReqID.Store(c.nextReqID.Load())
		if err := next.connectContext(ctx); err == nil {
			// Close only this private socket on cancellation. Client.Close
			// would block behind the in-flight request's lock.
			conn := next.Conn
			stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
			report, err := next.restoreSession(token, lease, snapshot)
			if stop() && ctx.Err() == nil && err == nil {
				c.reqMu.Lock()
				c.stateMu.Lock()
				c.state, c.SessionID = next.state, next.SessionID
				c.nextReqID.Store(next.nextReqID.Load())
				c.Conn, c.binaryData = next.Conn, next.binaryData
				c.stateMu.Unlock()
				c.reqMu.Unlock()
				return report, nil
			}
			_ = next.Close()
			if ctx.Err() == nil && !isTransientClientError(err) {
				return RecoveryReport{}, err
			}
		}
		// Keep the first retry fast. Stagger later attempts from mounts
		// sharing a failed link without shortening a caller's initial wait.
		wait := delay
		if delay > retryDelay {
			wait = max(retryDelay, delay-time.Duration(rand.Int64N(int64(delay/4)+1)))
		}
		if !waitForRetry(ctx, wait) {
			break
		}
		if delay < maxDelay {
			delay = min(2*delay, maxDelay)
		}
	}
	if err := ctx.Err(); err != nil {
		return RecoveryReport{}, err
	}
	return RecoveryReport{}, ErrStallTimeout
}

func (c *Client) restoreSession(token string, lease uint32, snapshot RecoverySnapshot) (RecoveryReport, error) {
	if _, err := c.Hello(); err != nil {
		return RecoveryReport{}, fmt.Errorf("renegotiate protocol: %w", err)
	}
	if _, err := c.Authenticate(token); err != nil {
		return RecoveryReport{}, fmt.Errorf("reauthenticate: %w", err)
	}
	if _, err := c.ResumeSession(snapshot.SessionID, snapshot.ClientInstanceID); err != nil {
		if !hasProtocolCode(err, protocol.ErrSessionExpired, protocol.ErrSessionNotFound) {
			return RecoveryReport{}, fmt.Errorf("resume session: %w", err)
		}
		// Node numbers and journal positions belong to the old server. Only
		// the root is well-defined across sessions. MaintainWatch will start
		// a new subscription with the new journal's starting position.
		if _, err := c.CreateSession(snapshot.ClientInstanceID, lease); err != nil {
			return RecoveryReport{}, fmt.Errorf("recreate session: %w", err)
		}
		return RecoveryReport{SessionID: c.sessionID(), Recreated: true}, nil
	}

	handles, err := c.RecoverHandles(snapshot.Handles)
	if err != nil {
		return RecoveryReport{}, fmt.Errorf("recover handles: %w", err)
	}
	cursors, err := c.RecoverDirCursors(snapshot.DirCursors)
	if err != nil {
		return RecoveryReport{}, fmt.Errorf("recover directory cursors: %w", err)
	}
	watches, err := c.ResubscribeWatches(snapshot.Watches)
	if err != nil {
		return RecoveryReport{}, fmt.Errorf("resubscribe watches: %w", err)
	}
	nodes, err := c.RevalidateNodes(snapshot.NodeIDs)
	if err != nil {
		return RecoveryReport{}, fmt.Errorf("revalidate nodes: %w", err)
	}
	return RecoveryReport{
		SessionID: c.sessionID(), Handles: handles.Handles, DirCursors: cursors.Cursors,
		Watches: watches.Watches, Nodes: nodes.Entries,
	}, nil
}

func hasProtocolCode(err error, codes ...protocol.ErrorCode) bool {
	var protocolErr *ProtocolError
	if !errors.As(err, &protocolErr) {
		return false
	}
	for _, code := range codes {
		if protocolErr.Code == code {
			return true
		}
	}
	return false
}

func isTransientClientError(err error) bool {
	if err == nil {
		return false
	}
	var protocolErr *ProtocolError
	if errors.As(err, &protocolErr) {
		return protocolErr.Retryable ||
			protocolErr.Code == protocol.ErrSessionExpired ||
			protocolErr.Code == protocol.ErrSessionNotFound
	}
	var netErr net.Error
	return errors.As(err, &netErr) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, io.ErrClosedPipe) ||
		errors.Is(err, io.ErrShortWrite) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, ErrNotConnected)
}

func waitForRetry(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
