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
		case <-timer.C:
		}
		if _, err := c.Heartbeat(); err == nil {
			continue
		}
		report, err := c.reconnectAndRecover(ctx, opts.AuthToken, opts.RetryDelay)
		if err != nil {
			return err
		}
		if opts.OnRecovered != nil {
			if err := opts.OnRecovered(report); err != nil {
				return err
			}
		}
	}
}

func (c *Client) heartbeatInterval() time.Duration {
	state := c.SnapshotState()
	lease := time.Duration(state.LeaseSeconds) * time.Second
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
	snapshot := c.SnapshotRecoveryState()
	sessionRecreated := false
reconnectLoop:
	for {
		if err := ctx.Err(); err != nil {
			return RecoveryReport{}, nil
		}
		_ = c.Close()
		c.setSessionID(0)
		if err := c.Connect(); err != nil {
			if !waitForRetry(ctx, retryDelay) {
				return RecoveryReport{}, nil
			}
			continue
		}
		if _, err := c.Hello(); err != nil {
			if !isTransientClientError(err) {
				return RecoveryReport{}, fmt.Errorf("renegotiate protocol: %w", err)
			}
			if !waitForRetry(ctx, retryDelay) {
				return RecoveryReport{}, nil
			}
			continue
		}
		if _, err := c.Auth(token); err != nil {
			if !isTransientClientError(err) {
				return RecoveryReport{}, fmt.Errorf("reauthenticate: %w", err)
			}
			if !waitForRetry(ctx, retryDelay) {
				return RecoveryReport{}, nil
			}
			continue
		}

		recreated := false
		if _, err := c.ResumeSession(snapshot.SessionID, snapshot.ClientInstanceID); err != nil {
			if !hasProtocolCode(err, protocol.ErrSessionExpired, protocol.ErrSessionNotFound) {
				if !isTransientClientError(err) {
					return RecoveryReport{}, fmt.Errorf("resume session: %w", err)
				}
				if !waitForRetry(ctx, retryDelay) {
					return RecoveryReport{}, nil
				}
				continue
			}
			lease := c.SnapshotState().LeaseSeconds
			if lease == 0 {
				lease = 30
			}
			if _, createErr := c.CreateSession(snapshot.ClientInstanceID, lease); createErr != nil {
				if !isTransientClientError(createErr) {
					return RecoveryReport{}, fmt.Errorf("recreate session: %w", createErr)
				}
				if !waitForRetry(ctx, retryDelay) {
					return RecoveryReport{}, nil
				}
				continue
			}
			recreated = true
			sessionRecreated = true
			snapshot.SessionID = c.sessionID()
		}

		report := RecoveryReport{SessionID: c.sessionID(), Recreated: recreated || sessionRecreated}
		if len(snapshot.Handles) > 0 {
			resp, err := requestDecode[protocol.RecoverHandlesResp](c, protocol.ChannelRecovery, protocol.OpcodeRecoverHandlesReq, protocol.RecoverHandlesReq{Handles: snapshot.Handles})
			if err != nil {
				if isTransientClientError(err) {
					if !waitForRetry(ctx, retryDelay) {
						return RecoveryReport{}, nil
					}
					continue reconnectLoop
				}
				return RecoveryReport{}, fmt.Errorf("recover handles: %w", err)
			}
			report.Handles = resp.Handles
		}
		if len(snapshot.NodeIDs) > 0 {
			resp, err := requestDecode[protocol.RevalidateResp](c, protocol.ChannelRecovery, protocol.OpcodeRevalidateReq, protocol.RevalidateReq{NodeIDs: snapshot.NodeIDs})
			if err != nil {
				if isTransientClientError(err) {
					if !waitForRetry(ctx, retryDelay) {
						return RecoveryReport{}, nil
					}
					continue reconnectLoop
				}
				return RecoveryReport{}, fmt.Errorf("revalidate nodes: %w", err)
			}
			report.Nodes = resp.Entries
		}
		if len(snapshot.Watches) > 0 {
			resp, err := requestDecode[protocol.ResubscribeResp](c, protocol.ChannelRecovery, protocol.OpcodeResubscribeReq, protocol.ResubscribeReq{Watches: snapshot.Watches})
			if err != nil {
				if isTransientClientError(err) {
					if !waitForRetry(ctx, retryDelay) {
						return RecoveryReport{}, nil
					}
					continue reconnectLoop
				}
				return RecoveryReport{}, fmt.Errorf("resubscribe watches: %w", err)
			}
			report.Watches = resp.Watches
		}
		if len(snapshot.DirCursors) > 0 {
			resp, err := requestDecode[protocol.RecoverDirCursorsResp](c, protocol.ChannelRecovery, protocol.OpcodeRecoverDirCursorsReq, protocol.RecoverDirCursorsReq{Cursors: snapshot.DirCursors})
			if err != nil {
				if isTransientClientError(err) {
					if !waitForRetry(ctx, retryDelay) {
						return RecoveryReport{}, nil
					}
					continue reconnectLoop
				}
				return RecoveryReport{}, fmt.Errorf("recover directory cursors: %w", err)
			}
			report.DirCursors = resp.Cursors
		}
		c.applyRecoveredHandlesWithSpecs(report.Handles, snapshot.Handles)
		c.applyRevalidatedNodes(report.Nodes)
		c.applyResubscribedWatchesWithSpecs(report.Watches, snapshot.Watches)
		c.applyRecoveredDirCursors(report.DirCursors)
		return report, nil
	}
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
