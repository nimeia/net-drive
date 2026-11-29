package clientcore

import "developer-mount/internal/protocol"

func (c *Client) RecoverHandles(handles []protocol.RecoverHandleSpec) (protocol.RecoverHandlesResp, error) {
	resp, err := requestDecode[protocol.RecoverHandlesResp](c, protocol.ChannelRecovery, protocol.OpcodeRecoverHandlesReq, protocol.RecoverHandlesReq{Handles: handles})
	if err != nil {
		return protocol.RecoverHandlesResp{}, err
	}
	c.applyRecoveredHandlesWithSpecs(resp.Handles, handles)
	return resp, nil
}

func (c *Client) RevalidateNodes(nodeIDs []uint64) (protocol.RevalidateResp, error) {
	resp, err := requestDecode[protocol.RevalidateResp](c, protocol.ChannelRecovery, protocol.OpcodeRevalidateReq, protocol.RevalidateReq{NodeIDs: nodeIDs})
	if err != nil {
		return protocol.RevalidateResp{}, err
	}
	c.applyRevalidatedNodes(resp.Entries)
	return resp, nil
}

func (c *Client) ResubscribeWatches(watches []protocol.ResubscribeSpec) (protocol.ResubscribeResp, error) {
	resp, err := requestDecode[protocol.ResubscribeResp](c, protocol.ChannelRecovery, protocol.OpcodeResubscribeReq, protocol.ResubscribeReq{Watches: watches})
	if err != nil {
		return protocol.ResubscribeResp{}, err
	}
	c.applyResubscribedWatchesWithSpecs(resp.Watches, watches)
	return resp, nil
}

func (c *Client) RecoverDirCursors(cursors []protocol.RecoverDirCursorSpec) (protocol.RecoverDirCursorsResp, error) {
	resp, err := requestDecode[protocol.RecoverDirCursorsResp](c, protocol.ChannelRecovery, protocol.OpcodeRecoverDirCursorsReq, protocol.RecoverDirCursorsReq{Cursors: cursors})
	if err != nil {
		return protocol.RecoverDirCursorsResp{}, err
	}
	c.applyRecoveredDirCursors(resp.Cursors)
	return resp, nil
}
