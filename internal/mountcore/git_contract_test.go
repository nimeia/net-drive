package mountcore

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"developer-mount/internal/protocol"
)

func TestCreateDirectoryExistingReturnsAlreadyExists(t *testing.T) {
	client := newFakeClient()
	mount := New(client, Options{RootNodeID: 1, VolumeName: "workspace"})
	if _, err := mount.CreateDirectory("/.git"); err != nil {
		t.Fatalf("CreateDirectory(.git) error = %v", err)
	}
	_, err := mount.CreateDirectory("/.git")
	if !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("duplicate CreateDirectory(.git) error = %v, want ErrAlreadyExists", err)
	}
	if strings.Contains(strings.ToLower(err.Error()), "permission") {
		t.Fatalf("duplicate mkdir mapped to permission: %v", err)
	}
}

func TestGitInitSequenceMkdirHEADIndex(t *testing.T) {
	client := newFakeClient()
	mount := New(client, Options{RootNodeID: 1, VolumeName: "workspace"})
	for _, dir := range []string{"/.git", "/.git/objects", "/.git/objects/pack", "/.git/refs", "/.git/refs/heads"} {
		if _, err := mount.CreateDirectory(dir); err != nil {
			t.Fatalf("CreateDirectory(%s) error = %v", dir, err)
		}
	}
	if _, err := mount.CreateDirectory("/.git"); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("mkdir existing .git error = %v, want ErrAlreadyExists", err)
	}

	head, err := mount.Create("/.git/HEAD", false)
	if err != nil {
		t.Fatalf("Create(HEAD) error = %v", err)
	}
	if _, err := mount.Write(head.HandleID, 0, []byte("ref: refs/heads/main\n")); err != nil {
		t.Fatalf("Write(HEAD) error = %v", err)
	}
	if err := mount.Flush(head.HandleID); err != nil {
		t.Fatalf("Flush(HEAD) error = %v", err)
	}
	if err := mount.Close(head.HandleID); err != nil {
		t.Fatalf("Close(HEAD) error = %v", err)
	}

	index, err := mount.Create("/.git/index", false)
	if err != nil {
		t.Fatalf("Create(index) error = %v", err)
	}
	if _, err := mount.Write(index.HandleID, 0, []byte("DIRC")); err != nil {
		t.Fatalf("Write(index) error = %v", err)
	}
	if err := mount.Close(index.HandleID); err != nil {
		t.Fatalf("Close(index) error = %v", err)
	}

	empty, err := mount.OpenDirectory("/.git/objects/pack")
	if err != nil {
		t.Fatalf("OpenDirectory(empty pack) error = %v", err)
	}
	page, err := mount.ReadDirectory(empty.HandleID, 0, 16)
	if err != nil {
		t.Fatalf("ReadDirectory(empty pack) error = %v", err)
	}
	if len(page.Entries) != 0 {
		t.Fatalf("empty pack dir entries = %d, want 0", len(page.Entries))
	}
	_ = mount.Close(empty.HandleID)

	info, err := mount.GetAttr("/.git/HEAD")
	if err != nil {
		t.Fatalf("GetAttr(HEAD) error = %v", err)
	}
	if info.Size == 0 {
		t.Fatalf("HEAD size = 0")
	}
}

func TestGitHotPathCacheHitAndWatchInvalidation(t *testing.T) {
	client := newFakeClient()
	mount := New(client, Options{RootNodeID: 1, VolumeName: "workspace", PathCacheTTL: time.Millisecond})
	if _, err := mount.CreateDirectory("/.git"); err != nil {
		t.Fatalf("CreateDirectory(.git) error = %v", err)
	}
	created, err := mount.Create("/.git/HEAD", false)
	if err != nil {
		t.Fatalf("Create(HEAD) error = %v", err)
	}
	payload := []byte("ref: refs/heads/main\n")
	if _, err := mount.Write(created.HandleID, 0, payload); err != nil {
		t.Fatalf("Write(HEAD) error = %v", err)
	}
	if err := mount.Close(created.HandleID); err != nil {
		t.Fatalf("Close(HEAD) error = %v", err)
	}

	if _, err := mount.GetAttr("/.git/HEAD"); err != nil {
		t.Fatalf("GetAttr(HEAD) error = %v", err)
	}
	lookups := client.lookupCount
	getAttrs := client.getAttrCount
	if _, err := mount.GetAttr("/.git/HEAD"); err != nil {
		t.Fatalf("GetAttr(HEAD) second error = %v", err)
	}
	if client.lookupCount != lookups {
		t.Fatalf("git HEAD lookupCount increased %d -> %d", lookups, client.lookupCount)
	}
	if client.getAttrCount != getAttrs {
		t.Fatalf("git HEAD getAttrCount increased %d -> %d, want cache hit", getAttrs, client.getAttrCount)
	}

	opened, err := mount.Open("/.git/HEAD")
	if err != nil {
		t.Fatalf("Open(HEAD) error = %v", err)
	}
	first, err := mount.Read(opened.HandleID, 0, 64)
	if err != nil {
		t.Fatalf("Read(HEAD) error = %v", err)
	}
	if string(first.Data) != string(payload) {
		t.Fatalf("Read(HEAD) = %q", first.Data)
	}
	_ = mount.Close(opened.HandleID)
	reads := client.readCount
	opened, err = mount.Open("/.git/HEAD")
	if err != nil {
		t.Fatalf("Open(HEAD) again error = %v", err)
	}
	second, err := mount.Read(opened.HandleID, 0, 64)
	if err != nil {
		t.Fatalf("Read(HEAD cached) error = %v", err)
	}
	if string(second.Data) != string(payload) {
		t.Fatalf("cached HEAD = %q", second.Data)
	}
	_ = mount.Close(opened.HandleID)
	if client.readCount != reads {
		t.Fatalf("git small-file cache missed: readCount %d -> %d", reads, client.readCount)
	}

	mount.InvalidateEvents([]protocol.WatchEvent{{Path: "/.git/HEAD", EventType: protocol.EventContentChanged}})
	if snap := mount.Snapshot(); snap.GitSmallFiles != 0 {
		t.Fatalf("GitSmallFiles after watch = %d, want 0", snap.GitSmallFiles)
	}
}

func TestGitCaseEmptyDirAndReadOnlyMode(t *testing.T) {
	client := newFakeClient()
	mount := New(client, Options{RootNodeID: 1, VolumeName: "workspace"})
	if _, err := mount.CreateDirectory("/.git"); err != nil {
		t.Fatalf("CreateDirectory(.git) error = %v", err)
	}
	info, err := mount.Lookup("/.GIT")
	if err != nil {
		t.Fatalf("Lookup(.GIT) error = %v", err)
	}
	if !info.IsDirectory {
		t.Fatalf("Lookup(.GIT) is not a directory")
	}
	created, err := mount.Create("/readonly.txt", false)
	if err != nil {
		t.Fatalf("Create(readonly) error = %v", err)
	}
	client.mu.Lock()
	node := client.nodes[created.Info.NodeID]
	node.Mode = 0444
	client.nodes[created.Info.NodeID] = node
	client.mu.Unlock()
	if err := mount.Close(created.HandleID); err != nil {
		t.Fatalf("Close(readonly) error = %v", err)
	}
	mount.InvalidateEvents([]protocol.WatchEvent{{Path: "/readonly.txt"}})
	got, err := mount.GetAttr("/readonly.txt")
	if err != nil {
		t.Fatalf("GetAttr(readonly) error = %v", err)
	}
	if got.Mode&0222 != 0 && got.Mode != 0 {
		if got.Mode != 0444 {
			t.Fatalf("readonly mode = %o, want 0444", got.Mode)
		}
	}
}

func TestGitStatusWalkRecordsBaseline(t *testing.T) {
	client := newFakeClient()
	const n = 1000
	client.mu.Lock()
	srcID := uint64(2)
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("f-%04d.go", i)
		nodeID := uint64(10000 + i)
		client.nodes[nodeID] = protocol.NodeInfo{NodeID: nodeID, ParentNodeID: srcID, Name: name, FileType: protocol.FileTypeFile, Size: 12, Mode: 0644}
		client.children[srcID] = append(client.children[srcID], protocol.DirEntry{NodeID: nodeID, Name: name, FileType: protocol.FileTypeFile, Size: 12})
		client.fileData[nodeID] = []byte("package main")
	}
	client.mu.Unlock()
	mount := New(client, Options{RootNodeID: 1, VolumeName: "workspace"})
	started := time.Now()
	for i := 0; i < n; i++ {
		path := fmt.Sprintf("/src/f-%04d.go", i)
		if _, err := mount.GetAttr(path); err != nil {
			t.Fatalf("GetAttr(%s) error = %v", path, err)
		}
	}
	elapsed := time.Since(started)
	t.Logf("git-status-walk-1000 getattr=%s lookups=%d getattrs=%d", elapsed, client.lookupCount, client.getAttrCount)
	if elapsed > 15*time.Second {
		t.Fatalf("1000-file getattr walk took %s", elapsed)
	}
}

func TestNotifyCoversCreateDeleteRenameSubdir(t *testing.T) {
	client := newFakeClient()
	var mu sync.Mutex
	got := map[string]uint32{}
	mount := New(client, Options{RootNodeID: 1, VolumeName: "workspace", OnNotify: func(path string, action uint32) {
		mu.Lock()
		got[path] |= action
		mu.Unlock()
	}})
	mount.InvalidateEvents([]protocol.WatchEvent{
		{EventType: protocol.EventCreate, Path: "/src/new.go"},
		{EventType: protocol.EventDelete, Path: "/src/old.go"},
		{EventType: protocol.EventRenameFrom, Path: "/src/a.go", OldPath: "/src/a.go"},
		{EventType: protocol.EventRenameTo, Path: "/src/sub/b.go", OldPath: "/src/a.go"},
	})
	mu.Lock()
	defer mu.Unlock()
	if got["/src/new.go"]&NotifyCreate == 0 {
		t.Fatalf("create notify missing: %#v", got)
	}
	if got["/src/old.go"]&NotifyUnlink == 0 {
		t.Fatalf("delete notify missing: %#v", got)
	}
	if got["/src/sub/b.go"]&NotifyCreate == 0 {
		t.Fatalf("rename subdir notify missing: %#v", got)
	}
}

func TestWatchOverflowMarksDegraded(t *testing.T) {
	mount := New(newFakeClient(), Options{RootNodeID: 1})
	mount.RecordWatchOverflow()
	health := mount.WatchHealth()
	if !health.Degraded || health.OverflowCount != 1 || !health.Rebuild {
		t.Fatalf("overflow health = %+v", health)
	}
}
