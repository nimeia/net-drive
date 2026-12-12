package clientcore

import (
	"fmt"
	"slices"

	"developer-mount/internal/protocol"
)

// Keep the original request order. Only publish the result when every batch
// has succeeded, so a retry can still use the original recovery keys.
func recoveryBatches[In, Out any](items []In, request func([]In) ([]Out, error)) ([]Out, error) {
	out := make([]Out, 0, len(items))
	for chunk := range slices.Chunk(items, protocol.MaxRecoveryItems) {
		batch, err := request(chunk)
		if err != nil {
			return nil, err
		}
		if len(batch) != len(chunk) {
			return nil, fmt.Errorf("recovery returned %d results for %d items", len(batch), len(chunk))
		}
		out = append(out, batch...)
	}
	return out, nil
}

func (c *Client) RecoverHandles(handles []protocol.RecoverHandleSpec) (protocol.RecoverHandlesResp, error) {
	results, err := recoveryBatches(handles, func(batch []protocol.RecoverHandleSpec) ([]protocol.RecoverHandleResult, error) {
		resp, err := requestDecode[protocol.RecoverHandlesResp](c, protocol.ChannelRecovery, protocol.OpcodeRecoverHandlesReq, protocol.RecoverHandlesReq{Handles: batch})
		return resp.Handles, err
	})
	if err != nil {
		return protocol.RecoverHandlesResp{}, err
	}
	c.applyRecoveredHandlesWithSpecs(results, handles)
	return protocol.RecoverHandlesResp{Handles: results}, nil
}

func (c *Client) RevalidateNodes(nodeIDs []uint64) (protocol.RevalidateResp, error) {
	results, err := recoveryBatches(nodeIDs, func(batch []uint64) ([]protocol.RevalidateEntry, error) {
		resp, err := requestDecode[protocol.RevalidateResp](c, protocol.ChannelRecovery, protocol.OpcodeRevalidateReq, protocol.RevalidateReq{NodeIDs: batch})
		return resp.Entries, err
	})
	if err != nil {
		return protocol.RevalidateResp{}, err
	}
	c.applyRevalidatedNodes(results)
	return protocol.RevalidateResp{Entries: results}, nil
}

func (c *Client) ResubscribeWatches(watches []protocol.ResubscribeSpec) (protocol.ResubscribeResp, error) {
	results, err := recoveryBatches(watches, func(batch []protocol.ResubscribeSpec) ([]protocol.ResubscribeResult, error) {
		resp, err := requestDecode[protocol.ResubscribeResp](c, protocol.ChannelRecovery, protocol.OpcodeResubscribeReq, protocol.ResubscribeReq{Watches: batch})
		return resp.Watches, err
	})
	if err != nil {
		return protocol.ResubscribeResp{}, err
	}
	c.applyResubscribedWatchesWithSpecs(results, watches)
	return protocol.ResubscribeResp{Watches: results}, nil
}

func (c *Client) RecoverDirCursors(cursors []protocol.RecoverDirCursorSpec) (protocol.RecoverDirCursorsResp, error) {
	results, err := recoveryBatches(cursors, func(batch []protocol.RecoverDirCursorSpec) ([]protocol.RecoverDirCursorResult, error) {
		resp, err := requestDecode[protocol.RecoverDirCursorsResp](c, protocol.ChannelRecovery, protocol.OpcodeRecoverDirCursorsReq, protocol.RecoverDirCursorsReq{Cursors: batch})
		return resp.Cursors, err
	})
	if err != nil {
		return protocol.RecoverDirCursorsResp{}, err
	}
	c.applyRecoveredDirCursors(results)
	return protocol.RecoverDirCursorsResp{Cursors: results}, nil
}
