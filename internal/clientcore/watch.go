package clientcore

import (
	"context"
	"errors"
	"io"
	"net"
	"time"

	"developer-mount/internal/protocol"
)

type WatchOptions struct {
	NodeID    uint64
	Recursive bool
	PollEvery time.Duration
	MaxEvents uint32
	// InvalidateOnOverflow skips the subtree download for clients whose
	// OnResync callback discards all cached state and refetches on demand.
	InvalidateOnOverflow bool
	OnEvents             func([]protocol.WatchEvent) error
	OnResync             func(protocol.ResyncResp) error
}

func (c *Client) Subscribe(nodeID uint64, recursive bool) (protocol.SubscribeResp, error) {
	resp, err := requestDecode[protocol.SubscribeResp](c, protocol.ChannelEvents, protocol.OpcodeSubscribeReq, protocol.SubscribeReq{NodeID: nodeID, Recursive: recursive})
	if err != nil {
		return protocol.SubscribeResp{}, err
	}
	c.updateWatch(TrackedWatch{WatchID: resp.WatchID, NodeID: nodeID, Recursive: recursive, LastSeenSeq: resp.StartSeq, LastAckedSeq: resp.StartSeq})
	return resp, nil
}

func (c *Client) PollEvents(watchID, afterSeq uint64, maxEvents uint32) (protocol.PollEventsResp, error) {
	resp, err := requestDecode[protocol.PollEventsResp](c, protocol.ChannelEvents, protocol.OpcodePollEventsReq, protocol.PollEventsReq{WatchID: watchID, AfterSeq: afterSeq, MaxEvents: maxEvents})
	if err != nil {
		return protocol.PollEventsResp{}, err
	}
	var lastDelivered uint64
	nodeIDs := make([]uint64, 0, len(resp.Events))
	for _, event := range resp.Events {
		if event.EventSeq > lastDelivered {
			lastDelivered = event.EventSeq
		}
		nodeIDs = append(nodeIDs, event.NodeID, event.ParentNodeID, event.OldParentNodeID)
	}
	if lastDelivered != 0 {
		c.markWatchSeen(watchID, lastDelivered)
	}
	c.trackNodeIDs(nodeIDs...)
	return resp, nil
}

func (c *Client) AckEvents(watchID, eventSeq uint64) (protocol.AckEventsResp, error) {
	resp, err := requestDecode[protocol.AckEventsResp](c, protocol.ChannelEvents, protocol.OpcodeAckEventsReq, protocol.AckEventsReq{WatchID: watchID, EventSeq: eventSeq})
	if err != nil {
		return protocol.AckEventsResp{}, err
	}
	c.markWatchAcked(watchID, resp.AckedSeq)
	return resp, nil
}

func (c *Client) Resync(watchID uint64) (protocol.ResyncResp, error) {
	resp, err := requestDecode[protocol.ResyncResp](c, protocol.ChannelEvents, protocol.OpcodeResyncReq, protocol.ResyncReq{WatchID: watchID})
	if err != nil {
		return protocol.ResyncResp{}, err
	}
	nodeIDs := make([]uint64, 0, len(resp.Entries))
	for _, entry := range resp.Entries {
		nodeIDs = append(nodeIDs, entry.Entry.NodeID, entry.Entry.ParentNodeID)
	}
	c.trackNodeIDs(nodeIDs...)
	c.markWatchSeen(watchID, resp.SnapshotSeq)
	return resp, nil
}

func (c *Client) Unsubscribe(watchID uint64) (protocol.UnsubscribeResp, error) {
	resp, err := requestDecode[protocol.UnsubscribeResp](c, protocol.ChannelEvents, protocol.OpcodeUnsubscribeReq, protocol.UnsubscribeReq{WatchID: watchID})
	if err != nil {
		return protocol.UnsubscribeResp{}, err
	}
	c.removeWatch(watchID)
	return resp, nil
}

func (c *Client) MaintainWatch(ctx context.Context, opts WatchOptions) error {
	if opts.NodeID == 0 {
		opts.NodeID = c.RootNodeID
	}
	if opts.PollEvery <= 0 {
		opts.PollEvery = 250 * time.Millisecond
	}
	if opts.MaxEvents == 0 {
		opts.MaxEvents = 256
	}

	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		watch, ok := c.trackedWatch(opts.NodeID, opts.Recursive)
		if !ok {
			if _, err := c.Subscribe(opts.NodeID, opts.Recursive); err != nil {
				if !retryableWatchError(err) {
					return err
				}
				if !waitForRetry(ctx, opts.PollEvery) {
					return nil
				}
				continue
			}
			watch, _ = c.trackedWatch(opts.NodeID, opts.Recursive)
		}

		resp, err := c.PollEvents(watch.WatchID, watch.LastAckedSeq, opts.MaxEvents)
		if err != nil {
			var protocolErr *ProtocolError
			if errors.As(err, &protocolErr) && protocolErr.Code == protocol.ErrWatchNotFound {
				c.removeWatch(watch.WatchID)
			} else if !retryableWatchError(err) {
				return err
			}
			if !waitForRetry(ctx, opts.PollEvery) {
				return nil
			}
			continue
		}

		if resp.NeedsResync {
			snapshot := protocol.ResyncResp{WatchID: watch.WatchID, SnapshotSeq: resp.LatestSeq}
			if !opts.InvalidateOnOverflow || opts.OnResync == nil {
				snapshot, err = c.Resync(watch.WatchID)
			}
			if err != nil {
				if !retryableWatchError(err) {
					return err
				}
				if !waitForRetry(ctx, opts.PollEvery) {
					return nil
				}
				continue
			}
			if opts.OnResync != nil {
				if err := opts.OnResync(snapshot); err != nil {
					return err
				}
			}
			if _, err := c.AckEvents(watch.WatchID, snapshot.SnapshotSeq); err != nil {
				if !retryableWatchError(err) {
					return err
				}
				continue
			}
		} else if len(resp.Events) > 0 {
			if opts.OnEvents != nil {
				if err := opts.OnEvents(resp.Events); err != nil {
					return err
				}
			}
			lastSeq := resp.Events[len(resp.Events)-1].EventSeq
			if _, err := c.AckEvents(watch.WatchID, lastSeq); err != nil {
				if !retryableWatchError(err) {
					return err
				}
				continue
			}
		}

		if !waitForRetry(ctx, opts.PollEvery) {
			return nil
		}
	}
}

func (c *Client) trackedWatch(nodeID uint64, recursive bool) (TrackedWatch, bool) {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	for _, watch := range c.state.TrackedWatches {
		if watch.NodeID == nodeID && watch.Recursive == recursive {
			return watch, true
		}
	}
	return TrackedWatch{}, false
}

func retryableWatchError(err error) bool {
	if err == nil {
		return false
	}
	var protocolErr *ProtocolError
	if errors.As(err, &protocolErr) {
		return protocolErr.Retryable ||
			protocolErr.Code == protocol.ErrAuthRequired ||
			protocolErr.Code == protocol.ErrSessionExpired ||
			protocolErr.Code == protocol.ErrSessionNotFound ||
			protocolErr.Code == protocol.ErrWatchNotFound
	}
	var netErr net.Error
	return errors.As(err, &netErr) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, ErrNotConnected)
}
