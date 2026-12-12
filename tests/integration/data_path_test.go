package integration

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"developer-mount/internal/clientcore"
	"developer-mount/internal/protocol"
)

func TestNegotiatedDataAndInvalidateOnlyOverflow(t *testing.T) {
	root := t.TempDir()
	c := newConnectedClient(t, root, 2)
	if !slices.Contains(c.SnapshotState().ServerCapabilities, protocol.FeatureBinaryData) {
		t.Fatal("missing binary capability")
	}
	sub, err := c.Subscribe(c.RootNodeID, true)
	if err != nil {
		t.Fatal(err)
	}
	file, err := c.Create(c.RootNodeID, "payload.bin", false)
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte{0, 255, 128, 10}, 1<<18)
	for i := 0; i < 3; i++ {
		if _, err := c.Write(file.HandleID, int64(i), data); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.CloseHandle(file.HandleID); err != nil {
		t.Fatal(err)
	}
	h, err := c.OpenRead(file.Entry.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	read, err := c.Read(h.HandleID, 2, uint32(len(data)+1))
	if err != nil || read.Offset != 2 || !read.EOF || !bytes.Equal(read.Data, data) {
		t.Fatalf("large read offset=%d length=%d eof=%t err=%v", read.Offset, len(read.Data), read.EOF, err)
	}
	if _, err := c.CloseHandle(h.HandleID); err != nil {
		t.Fatal(err)
	}
	if disk, err := os.ReadFile(filepath.Join(root, "payload.bin")); err != nil || len(disk) != len(data)+2 || !bytes.Equal(disk[2:], data) {
		t.Fatalf("disk length=%d err=%v", len(disk), err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var snap protocol.ResyncResp
	err = c.MaintainWatch(ctx, clientcore.WatchOptions{Recursive: true, InvalidateOnOverflow: true, OnResync: func(r protocol.ResyncResp) error {
		snap = r
		cancel()
		return nil
	}})
	if err != nil || snap.WatchID != sub.WatchID || snap.SnapshotSeq <= sub.StartSeq || len(snap.Entries) != 0 {
		t.Fatalf("overflow watch=%d seq=%d entries=%d err=%v", snap.WatchID, snap.SnapshotSeq, len(snap.Entries), err)
	}
	if acked := c.SnapshotState().TrackedWatches[sub.WatchID].LastAckedSeq; acked != snap.SnapshotSeq {
		t.Fatalf("ack=%d want %d", acked, snap.SnapshotSeq)
	}
}
