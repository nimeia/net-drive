package mountcore

import (
	"fmt"
	"testing"
	"time"

	"developer-mount/internal/protocol"
)

func BenchmarkColdGetAttr(b *testing.B) {
	client := newFakeClient()
	mount := New(client, Options{PathCacheTTL: time.Hour})
	for b.Loop() {
		mount.invalidateFileLocked("/readme.md")
		if _, err := mount.GetAttr("/README.md"); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(client.lookupCount+client.getAttrCount)/float64(b.N), "RPC/op")
}

func BenchmarkInvalidateEvents(b *testing.B) {
	mount := New(newFakeClient(), Options{PathCacheTTL: time.Hour})
	events := make([]protocol.WatchEvent, 128)
	for i := range 16384 {
		path := fmt.Sprintf("/src/item-%05d.txt", i)
		if i < len(events) {
			events[i] = protocol.WatchEvent{Path: path, EventType: protocol.EventContentChanged}
		}
		mount.cacheIfCurrent(mount.cacheGeneration, path, protocol.NodeInfo{FileType: protocol.FileTypeFile})
	}
	for b.Loop() {
		mount.InvalidateEvents(events)
		for _, event := range events {
			mount.cacheIfCurrent(mount.cacheGeneration, event.Path, protocol.NodeInfo{FileType: protocol.FileTypeFile})
		}
	}
}
