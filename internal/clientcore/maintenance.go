package clientcore

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	AuthToken   string
	RetryDelay  time.Duration
	OnRecovered func(RecoveryReport) error
}

func (c *Client) MaintainSession(ctx context.Context, opts MaintenanceOptions) error {
	if opts.AuthToken == "" {
		return fmt.Errorf("maintenance auth token is required")
	}
	if opts.RetryDelay <= 0 {
		opts.RetryDelay = time.Second
	}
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
		report, err := c.reconnectAndRecover(ctx, opts.AuthToken, opts.RetryDelay)
		if err != nil {
			return err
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
	for ctx.Err() == nil {
		next := New(c.Addr)
		next.Dial, next.TLSConfig = c.Dial, c.TLSConfig
		next.DialTimeout, next.RequestTimeout = c.DialTimeout, c.RequestTimeout
		next.RootNodeID = c.RootNodeID
		next.nextReqID.Store(c.nextReqID.Load())
		if err := next.Connect(); err != nil {
			if !waitForRetry(ctx, retryDelay) {
				break
			}
			continue
		}
		report, err := next.restoreSession(token, lease, snapshot)
		if err != nil || ctx.Err() != nil {
			_ = next.Close()
			if ctx.Err() != nil {
				break
			}
			if !isTransientClientError(err) {
				return RecoveryReport{}, err
			}
			if !waitForRetry(ctx, retryDelay) {
				break
			}
			continue
		}
		c.reqMu.Lock()
		c.stateMu.Lock()
		c.state, c.SessionID = next.state, next.SessionID
		c.nextReqID.Store(next.nextReqID.Load())
		c.Conn, c.binaryData = next.Conn, next.binaryData
		c.stateMu.Unlock()
		c.reqMu.Unlock()
		return report, nil
	}
	return RecoveryReport{}, nil
}

func (c *Client) restoreSession(token string, lease uint32, snapshot RecoverySnapshot) (RecoveryReport, error) {
	if _, err := c.Hello(); err != nil {
		return RecoveryReport{}, fmt.Errorf("renegotiate protocol: %w", err)
	}
	if _, err := c.Auth(token); err != nil {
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
