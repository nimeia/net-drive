package clientcore

import (
	"errors"
	"net"
	"os"
	"slices"
	"testing"
	"time"

	"developer-mount/internal/protocol"
	"developer-mount/internal/transport"
)

type interruptedWriteConn struct {
	net.Conn
	writes int
}

func (c *interruptedWriteConn) Write(p []byte) (int, error) {
	c.writes++
	if c.writes == 1 {
		return len(p), nil
	}
	return min(len(p), 17), os.ErrDeadlineExceeded
}

func TestBinaryWriteFailureDiscardsStreamWithoutReplay(t *testing.T) {
	local, peer := net.Pipe()
	defer peer.Close()
	conn := &interruptedWriteConn{Conn: local}
	c := New("")
	c.Conn, c.binaryData = conn, true
	defer c.Close()
	if _, err := c.Write(1, 2, make([]byte, 256<<10)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("write error = %v", err)
	}
	if c.Conn != nil || c.binaryData || len(c.disconnected) != 1 || conn.writes != 2 {
		t.Fatalf("unexpected state after failed data: connected=%t binary=%t notifications=%d writes=%d", c.Conn != nil, c.binaryData, len(c.disconnected), conn.writes)
	}
	if _, err := c.Write(1, 2, []byte("new")); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("subsequent write reused failed stream: %v", err)
	}
}

func TestRPCDeadlineDiscardsConnectionAndWakesMaintenance(t *testing.T) {
	c := New("")
	local, peer := net.Pipe()
	defer peer.Close()
	c.Conn = local
	c.RequestTimeout = 100 * time.Millisecond
	defer c.Close()
	read := make(chan error, 1)
	go func() {
		_, _, err := transport.DecodeFrame(peer)
		read <- err
	}()
	if _, err := c.Hello(); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expected read timeout, got %v", err)
	}
	if err := <-read; err != nil {
		t.Fatal(err)
	}
	if _, err := c.Hello(); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("request reused the timed-out connection: %v", err)
	}
	select {
	case <-c.disconnected:
	default:
		t.Fatal("maintenance was not notified")
	}
}

func TestQueuedRPCExpiresWithoutClosingHealthyStream(t *testing.T) {
	c := New("")
	local, peer := net.Pipe()
	defer peer.Close()
	c.Conn = local
	c.RequestTimeout = 40 * time.Millisecond
	defer c.Close()
	c.reqMu.Lock()
	result := make(chan error, 1)
	go func() { _, err := c.Hello(); result <- err }()
	select {
	case err := <-result:
		c.reqMu.Unlock()
		if !errors.Is(err, ErrRequestQueueTimeout) || !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("queue error: %v", err)
		}
	case <-time.After(2 * time.Second):
		c.reqMu.Unlock()
		t.Fatal("request still waiting behind the active RPC")
	}
	stats := c.RequestQueueStats()
	if stats.Waits != 1 || stats.Timeouts != 1 || stats.MaxWait == 0 || stats.WaitTime != stats.MaxWait {
		t.Fatalf("queue stats: %+v", stats)
	}
	if c.Conn != local || len(c.disconnected) != 0 {
		t.Fatal("queued timeout invalidated the stream")
	}

	// A legacy server advertises no binary support. The following read must
	// still use JSON, even though a current client offers the new feature.
	c.RequestTimeout = time.Second
	go func() {
		for i, reply := range []any{protocol.HelloResp{}, protocol.ReadResp{Data: []byte("ok")}} {
			header, body, err := transport.DecodeFrame(peer)
			if err != nil {
				result <- err
				return
			}
			if header.Flags != protocol.FlagRequest || len(body) == 0 || body[0] != '{' || i == 1 && header.Opcode != protocol.OpcodeReadReq {
				result <- errors.New("unexpected legacy request")
				return
			}
			header.Opcode++
			header.Flags = protocol.FlagResponse
			frame, err := transport.PrepareFrame(header, reply)
			if err == nil {
				err = frame.Send(peer)
			}
			if err != nil {
				result <- err
				return
			}
		}
		result <- nil
	}()
	if _, err := c.Hello(); err != nil {
		t.Fatal(err)
	}
	read, err := c.Read(22, 0, 2)
	if err != nil || string(read.Data) != "ok" {
		t.Fatalf("legacy read %+v error %v", read, err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestRecoveryBatchesPublishOnlyCompleteResults(t *testing.T) {
	ids := make([]int, 2*protocol.MaxRecoveryItems+1)
	for i := range ids {
		ids[i] = i
	}
	var sizes []int
	got, err := recoveryBatches(ids, func(batch []int) ([]int, error) {
		sizes = append(sizes, len(batch))
		return batch, nil
	})
	if err != nil || !slices.Equal(ids, got) || !slices.Equal(sizes, []int{protocol.MaxRecoveryItems, protocol.MaxRecoveryItems, 1}) {
		t.Fatalf("batch sizes = %v, err = %v", sizes, err)
	}
	got, err = recoveryBatches(ids, func(batch []int) ([]int, error) {
		if len(batch) == 1 {
			return nil, nil
		}
		return batch, nil
	})
	if err == nil || got != nil {
		t.Fatalf("accepted a partial recovery: %d results, %v", len(got), err)
	}
}

func TestHistoryLimitPreservesLiveObjects(t *testing.T) {
	c := New("")
	c.updateHandle(TrackedHandle{HandleID: 11, NodeID: 2, Writable: true})
	c.updateWatch(TrackedWatch{WatchID: 12, NodeID: 3})
	c.updateDirCursor(TrackedDirCursor{DirCursorID: 13, NodeID: 4})
	for id := 5; id < 2*maxTrackedNodes; id++ {
		c.trackNodeIDs(uint64(id))
	}
	s := c.SnapshotRecoveryState()
	if len(s.NodeIDs) > maxTrackedNodes || !slices.Contains(s.NodeIDs, c.RootNodeID) || len(s.Handles) != 1 || len(s.Watches) != 1 || len(s.DirCursors) != 1 {
		t.Fatalf("recovery history=%d handles=%d watches=%d cursors=%d", len(s.NodeIDs), len(s.Handles), len(s.Watches), len(s.DirCursors))
	}
}
