package mountcore

import (
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"developer-mount/internal/clientcore"
	"developer-mount/internal/protocol"
)

func TestBrowsePathCacheLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := newFakeClient()
		m := New(client, Options{})
		file, err := m.Open("/README.md")
		if err != nil {
			t.Fatal(err)
		}
		dir, err := m.OpenDirectory("/src")
		if err != nil {
			t.Fatal(err)
		}
		const count = 4 * maxCachedPaths
		client.children[2] = make([]protocol.DirEntry, count)
		for i := range count {
			client.children[2][i] = protocol.DirEntry{NodeID: uint64(i + 10), Name: fmt.Sprintf("item-%05d", i), FileType: protocol.FileTypeFile}
		}
		var cookie uint64
		for cookie < count {
			page, err := m.ReadDirectory(dir.HandleID, cookie, 128)
			if err != nil || page.NextCookie != cookie+128 || len(page.Entries) != 128 {
				t.Fatalf("read at %d returned %d entries, next %d, err %v", cookie, len(page.Entries), page.NextCookie, err)
			}
			cookie = page.NextCookie
		}
		peak := len(m.pathCache)
		time.Sleep(m.opts.PathCacheTTL)
		afterTTL := len(m.Snapshot().CachedPaths)
		m.InvalidateEvents([]protocol.WatchEvent{{Path: "/src/item-00000"}})
		afterEvent := len(m.pathCache)
		m.ApplyRecovery(clientcore.RecoveryReport{
			Nodes: []protocol.RevalidateEntry{
				{NodeID: 1, Exists: true, Entry: client.nodes[1]},
				{NodeID: 2, Exists: true, Entry: client.nodes[2]},
				{NodeID: 4, Exists: true, Entry: client.nodes[4]},
			},
			Handles:    []protocol.RecoverHandleResult{{PreviousHandleID: file.RemoteHandleID, HandleID: 900, Size: 12}},
			DirCursors: []protocol.RecoverDirCursorResult{{PreviousDirCursorID: dir.RemoteCursorID, DirCursorID: 901}},
		})
		s := m.Snapshot()
		t.Logf("entries after %d paths=%d, at TTL=%d, after event=%d, after recovery=%d", count, peak, afterTTL, afterEvent, len(s.CachedPaths))
		if peak != maxCachedPaths+1 || afterTTL != 1 || afterEvent != 1 || len(s.CachedPaths) != 1 || s.CachedPaths[0] != "/" {
			t.Error("cache retained excess or expired paths")
		}
		if len(s.OpenFileHandles) != 1 || s.OpenFileHandles[0].RemoteHandleID != 900 || s.OpenFileHandles[0].Info.Size != 12 ||
			len(s.OpenDirHandles) != 1 || s.OpenDirHandles[0].RemoteCursorID != 901 {
			t.Error("cache eviction interfered with handle recovery")
		}
	})
}

func TestPathCacheReclaimsExpiredPathsDuringBrowseAndEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := New(newFakeClient(), Options{})
		for i := range 100 {
			m.cachePathLocked(fmt.Sprintf("/old-%d", i), protocol.NodeInfo{})
		}
		time.Sleep(m.opts.PathCacheTTL)
		m.cachePathLocked("/recent", protocol.NodeInfo{})
		if n := len(m.pathCache); n >= 102 || n <= 2 {
			t.Fatalf("one write should reclaim a bounded subset, got %d entries", n)
		}
		m.cachePathLocked("/recent", protocol.NodeInfo{Size: 2})
		m.InvalidateEvents([]protocol.WatchEvent{{Path: "/missing"}})
		if len(m.pathCache) != 2 || m.pathCache["/recent"].entry.Size != 2 || !slices.Equal(m.cacheKeys, []string{"/recent"}) {
			t.Fatalf("unrelated event retained %d cache entries and %d keys", len(m.pathCache), len(m.cacheKeys))
		}
		m.InvalidateAll()
		if len(m.cacheKeys) != 0 || len(m.pathCache) != 1 {
			t.Fatal("full invalidation retained paths")
		}
	})
}

func TestEvictedRefreshCannotBeRestoredFromOlderDirectory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := newFakeClient()
		m := New(client, Options{})
		dir, err := m.OpenDirectory("/src")
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
		node := client.nodes[3]
		node.Size = 42
		client.nodes[3] = node
		if _, err := m.GetAttr("/src/main.go"); err != nil {
			t.Fatal(err)
		}
		for i := range 2 * maxCachedPaths {
			m.cachePathLocked(fmt.Sprintf("/item-%d", i), protocol.NodeInfo{})
		}
		if _, ok := m.pathCache["/src/main.go"]; ok || len(m.cacheKeys) != maxCachedPaths || len(m.pathCache) != maxCachedPaths+1 {
			t.Fatal("expected refreshed path to be evicted at capacity")
		}
		page, err := m.ReadDirectory(dir.HandleID, 0, 0)
		if err != nil || len(page.Entries) != 1 || page.Entries[0].Size != 12 {
			t.Fatalf("old snapshot = %+v, err = %v", page, err)
		}
		info, err := m.Lookup("/src/main.go")
		if err != nil || info.Size != 42 {
			t.Fatalf("after eviction Lookup = %+v, err = %v", info, err)
		}
	})
}

func TestRecoveryDoesNotExtendExpiredPathsOrOrphanChildren(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := newFakeClient()
		m := New(client, Options{})
		m.cachePathLocked("/README.md", client.nodes[4])
		time.Sleep(m.opts.PathCacheTTL / 2)
		m.cachePathLocked("/src", client.nodes[2])
		m.cachePathLocked("/src/main.go", client.nodes[3])
		root := client.nodes[1]
		root.Mode = 0755
		m.cachePathLocked("/", root)
		time.Sleep(m.opts.PathCacheTTL / 2)
		report := clientcore.RecoveryReport{Nodes: []protocol.RevalidateEntry{
			{NodeID: 2, Exists: true, Entry: client.nodes[2]},
			{NodeID: 3, Exists: true, Entry: client.nodes[3]},
			{NodeID: 4, Exists: true, Entry: client.nodes[4]},
		}}
		report.Nodes[1].Entry.Size = 42
		m.ApplyRecovery(report)
		if got, err := m.Lookup("/"); err != nil || got.Mode == root.Mode {
			t.Fatalf("unvalidated root metadata survived recovery: %+v, %v", got, err)
		}
		if _, ok := m.pathCache["/readme.md"]; ok || m.pathCache["/src/main.go"].entry.Size != 42 {
			t.Fatal("recovery must update valid entries without reviving expired ones")
		}
		time.Sleep(m.opts.PathCacheTTL / 2)
		m.cachePathLocked("/src/main.go", client.nodes[3])
		time.Sleep(m.opts.PathCacheTTL / 2)
		report.Nodes[0].Entry.Name = "moved"
		m.ApplyRecovery(report)
		if _, ok := m.pathCache["/src/main.go"]; ok {
			t.Fatal("recovered child below an expired, renamed parent")
		}
	})
}
