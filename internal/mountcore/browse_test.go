package mountcore

import (
	"errors"
	"slices"
	"testing"
	"time"

	"developer-mount/internal/clientcore"
	"developer-mount/internal/protocol"
)

func TestGetAttrRefreshesCachedAndExpiredPaths(t *testing.T) {
	client := newFakeClient()
	m := New(client, Options{PathCacheTTL: time.Hour})
	check := func(size int64, lookups, attrs int) {
		t.Helper()
		node := client.nodes[3]
		node.Size, node.ModTime, node.Mode = size, "new", 0644
		client.nodes[3] = node
		got, err := m.GetAttr("\\src\\main.go")
		if err != nil || got != fileInfoFromNode("/src/main.go", node) {
			t.Fatalf("GetAttr = %+v, %v", got, err)
		}
		if client.lookupCount != lookups || client.getAttrCount != attrs {
			t.Fatalf("lookup=%d getattr=%d, want %d and %d", client.lookupCount, client.getAttrCount, lookups, attrs)
		}
	}
	check(10, 2, 0)
	check(20, 2, 1)
	cached := m.pathCache["/src/main.go"]
	cached.expiresAt = time.Time{}
	m.pathCache["/src/main.go"] = cached
	check(30, 3, 1)
	if _, err := m.GetAttr("/"); err != nil || client.getAttrCount != 2 {
		t.Fatalf("root refresh count=%d err=%v", client.getAttrCount, err)
	}
}

func TestDirectorySnapshotCannotRestoreOldMetadata(t *testing.T) {
	client := newFakeClient()
	m := New(client, Options{PathCacheTTL: time.Hour})
	dir, err := m.OpenDirectory("/src")
	if err != nil {
		t.Fatal(err)
	}
	readSnapshot := func() {
		t.Helper()
		page, err := m.ReadDirectory(dir.HandleID, 0, 0)
		if err != nil || len(page.Entries) != 1 || page.Entries[0].Size != 12 {
			t.Fatalf("snapshot=%+v err=%v", page, err)
		}
	}
	checkSize := func(size int64) {
		t.Helper()
		readSnapshot()
		info, err := m.Lookup("/src/main.go")
		if err != nil || info.Size != size {
			t.Fatalf("Lookup=%+v err=%v want size=%d", info, err, size)
		}
	}
	checkSize(12)
	if client.lookupCount != 1 {
		t.Fatal("listing did not prime path cache")
	}
	node := client.nodes[3]
	node.Size = 42
	client.nodes[3] = node
	if info, err := m.GetAttr("/src/main.go"); err != nil || info.Size != 42 || client.getAttrCount != 1 {
		t.Fatalf("refresh after listing=%+v err=%v", info, err)
	}
	// A short operation can finish within the same Windows clock tick.
	cached := m.pathCache["/src/main.go"]
	cached.expiresAt = m.directoryHandles[dir.HandleID].expiresAt
	m.pathCache["/src/main.go"] = cached
	checkSize(42)
	file, err := m.OpenWrite("/src/main.go", true)
	if err != nil {
		t.Fatal(err)
	}
	checkSize(0)
	if _, err := m.Write(file.HandleID, 0, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	checkSize(5)
	if _, err := m.Truncate(file.HandleID, 2); err != nil {
		t.Fatal(err)
	}
	checkSize(2)
	if _, err := m.Rename("/src/main.go", "/src/new.go", false); err != nil {
		t.Fatal(err)
	}
	// A real cursor retains the previous listing after rename.
	client.children[2] = append(client.children[2], protocol.DirEntry{NodeID: 3, Name: "main.go", Size: 12})
	if _, err := m.ReadDirectory(dir.HandleID, 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.pathCache["/src/main.go"]; ok {
		t.Fatal("old name restored by directory snapshot")
	}
}

type invalidateDuringLookup struct {
	*fakeClient
	invalidate func()
}

func (c *invalidateDuringLookup) Lookup(parent uint64, name string) (protocol.LookupResp, error) {
	resp, err := c.fakeClient.Lookup(parent, name)
	c.invalidate()
	return resp, err
}

func TestWatchInvalidationWinsAgainstInFlightLookup(t *testing.T) {
	client := &invalidateDuringLookup{fakeClient: newFakeClient()}
	m := New(client, Options{})
	client.invalidate = func() {
		m.InvalidateEvents([]protocol.WatchEvent{{Path: "readme.md"}})
	}
	if _, err := m.Lookup("/README.md"); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.pathCache["/readme.md"]; ok {
		t.Fatal("in-flight result repopulated invalidated path")
	}
}

func TestExpiredDirectoryDoesNotExtendPathTTL(t *testing.T) {
	client := newFakeClient()
	m := New(client, Options{})
	dir, err := m.OpenDirectory("/src")
	if err != nil {
		t.Fatal(err)
	}
	h := m.directoryHandles[dir.HandleID]
	h.expiresAt = time.Time{}
	m.directoryHandles[dir.HandleID] = h
	if _, err := m.ReadDirectory(dir.HandleID, 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.pathCache["/src/main.go"]; ok {
		t.Fatal("expired listing primed the path cache")
	}
}

func TestInvalidateEventsMatchesWholePathComponents(t *testing.T) {
	m := New(newFakeClient(), Options{})
	for _, path := range []string{"/src/a", "/src/b/c", "/src-old", "/dst", "/dst/child", "/keep"} {
		m.cachePathLocked(path, protocol.NodeInfo{})
	}
	m.InvalidateEvents([]protocol.WatchEvent{
		{Path: "Dst", OldPath: "\\SRC", EventType: protocol.EventRenameTo},
		{Path: "src", OldPath: "src"},
		{Path: "../keep"},
	})
	if got := m.Snapshot().CachedPaths; !slices.Equal(got, []string{"/", "/keep", "/src-old"}) {
		t.Fatalf("remaining cache = %v", got)
	}
	m.InvalidateEvents([]protocol.WatchEvent{{Path: "/"}})
	if got := m.Snapshot().CachedPaths; !slices.Equal(got, []string{"/"}) {
		t.Fatalf("after root invalidation = %v", got)
	}
}

func TestDirectoryResumeDiscardedOnEventAndRecovery(t *testing.T) {
	client := newFakeClient()
	m := New(client, Options{})
	dir, err := m.OpenDirectory("/src")
	if err != nil {
		t.Fatal(err)
	}
	visit := func(marker, want string, eof bool) {
		t.Helper()
		var got string
		done, err := m.ReadDirectoryAfter(dir.HandleID, marker, func(info FileInfo) bool {
			if got != "" {
				return false
			}
			got = info.Name
			return true
		})
		if err != nil || done != eof || got != want {
			t.Fatalf("marker=%q got=%q eof=%v err=%v", marker, got, done, err)
		}
	}
	client.children[2] = []protocol.DirEntry{{Name: "A"}, {Name: "B"}, {Name: "C"}}
	visit("", "A", false)
	client.children[2][1].Name = "B2"
	m.InvalidateEvents([]protocol.WatchEvent{{Path: "src/B"}})
	visit("A", "B2", false)
	client.dirCursorToNodeID[901] = 2
	client.children[2][2].Name = "C2"
	m.ApplyRecovery(clientcore.RecoveryReport{DirCursors: []protocol.RecoverDirCursorResult{{PreviousDirCursorID: dir.RemoteCursorID, DirCursorID: 901}}})
	visit("B2", "C2", true)
	if client.readDirCount != 3 {
		t.Fatalf("ReadDir calls = %d", client.readDirCount)
	}
	m.ApplyRecovery(clientcore.RecoveryReport{Recreated: true})
	if _, err := m.ReadDirectoryAfter(dir.HandleID, "", nil); !errors.Is(err, ErrInvalidHandle) {
		t.Fatalf("recreated session retained old cursor: %v", err)
	}
}
