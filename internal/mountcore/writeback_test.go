package mountcore

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"developer-mount/internal/protocol"
)

type gatedClient struct {
	*fakeClient
	mu       sync.Mutex
	writeErr error
	closeErr error
}

func (g *gatedClient) setWriteErr(err error) {
	g.mu.Lock()
	g.writeErr = err
	g.mu.Unlock()
}

func (g *gatedClient) setCloseErr(err error) {
	g.mu.Lock()
	g.closeErr = err
	g.mu.Unlock()
}

func (g *gatedClient) Write(handleID uint64, offset int64, data []byte) (protocol.WriteResp, error) {
	g.mu.Lock()
	err := g.writeErr
	g.mu.Unlock()
	if err != nil {
		return protocol.WriteResp{}, err
	}
	return g.fakeClient.Write(handleID, offset, data)
}

func (g *gatedClient) CloseHandle(handleID uint64) (protocol.CloseResp, error) {
	g.mu.Lock()
	err := g.closeErr
	g.mu.Unlock()
	if err != nil {
		return protocol.CloseResp{}, err
	}
	return g.fakeClient.CloseHandle(handleID)
}

func (f *fakeClient) fileBytes(nodeID uint64) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]byte(nil), f.fileData[nodeID]...)
}

func (f *fakeClient) setNode(nodeID uint64, mutate func(protocol.NodeInfo) protocol.NodeInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nodes[nodeID] = mutate(f.nodes[nodeID])
}

func newWritebackMount(t *testing.T, client ProtocolClient) (*Mount, string) {
	t.Helper()
	dir := t.TempDir()
	mount := New(client, Options{RootNodeID: 1, WritebackDir: dir, PathCacheTTL: time.Minute, WritebackLog: func(string) {}})
	t.Cleanup(mount.Stop)
	return mount, dir
}

func waitWriteback(t *testing.T, mount *Mount, want func([]WritebackSnapshot) bool) []WritebackSnapshot {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	var last []WritebackSnapshot
	for time.Now().Before(deadline) {
		last = mount.Snapshot().Writeback
		if want(last) {
			return last
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("writeback did not reach expected state: %+v", last)
	return last
}

func TestWritebackFlushSucceedsWhenRemoteWriteFails(t *testing.T) {
	client := &gatedClient{fakeClient: newFakeClient()}
	client.setWriteErr(errors.New("remote down"))
	mount, _ := newWritebackMount(t, client)

	handle, err := mount.OpenWrite("/README.md", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mount.Write(handle.HandleID, 0, []byte("cached")); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if err := mount.Flush(handle.HandleID); err != nil {
		t.Fatalf("Flush() error = %v, want local success", err)
	}
	waitWriteback(t, mount, func(entries []WritebackSnapshot) bool {
		return len(entries) == 1 && (entries[0].State == WritebackFailed || entries[0].State == WritebackPending || entries[0].State == WritebackUploading)
	})
	if got := string(client.fileBytes(4)); got != "readme.md" {
		t.Fatalf("remote bytes = %q, want original", got)
	}
}

func TestWritebackReadHitsDirtyCacheAndGetAttrSize(t *testing.T) {
	client := &gatedClient{fakeClient: newFakeClient()}
	client.setWriteErr(errors.New("remote down"))
	mount, _ := newWritebackMount(t, client)

	handle, err := mount.OpenWrite("/README.md", true)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("dirty-copy")
	if _, err := mount.Write(handle.HandleID, 0, payload); err != nil {
		t.Fatal(err)
	}
	if err := mount.Flush(handle.HandleID); err != nil {
		t.Fatal(err)
	}

	readHandle, err := mount.Open("/README.md")
	if err != nil {
		t.Fatal(err)
	}
	got, err := mount.Read(readHandle.HandleID, 0, 32)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Data) != string(payload) {
		t.Fatalf("Read() = %q, want dirty cache %q", got.Data, payload)
	}
	info, err := mount.GetAttr("/README.md")
	if err != nil {
		t.Fatal(err)
	}
	if info.Size != int64(len(payload)) {
		t.Fatalf("GetAttr().Size = %d, want %d", info.Size, len(payload))
	}
	if info.ModTime == "" {
		t.Fatal("GetAttr().ModTime empty on dirty writeback file")
	}
}

func TestWritebackUploadReachesRemote(t *testing.T) {
	client := newFakeClient()
	mount, _ := newWritebackMount(t, client)

	handle, err := mount.Create("/saved.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mount.Write(handle.HandleID, 0, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	if err := mount.Flush(handle.HandleID); err != nil {
		t.Fatal(err)
	}
	if err := mount.Close(handle.HandleID); err != nil {
		t.Fatal(err)
	}
	waitWriteback(t, mount, func(entries []WritebackSnapshot) bool { return len(entries) == 0 })

	info, err := mount.Lookup("/saved.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got := string(client.fileBytes(info.NodeID)); got != "hello" {
		t.Fatalf("remote bytes = %q, want hello", got)
	}
}

func TestWritebackUploadRespectsBandwidthCap(t *testing.T) {
	client := newFakeClient()
	dir := t.TempDir()
	mount := New(client, Options{
		RootNodeID:              1,
		WritebackDir:            dir,
		PathCacheTTL:            time.Minute,
		WritebackBytesPerSecond: 16 * 1024,
		WritebackLog:            func(string) {},
	})
	t.Cleanup(mount.Stop)

	payload := bytes.Repeat([]byte("a"), 32*1024)
	handle, err := mount.Create("/capped.bin", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mount.Write(handle.HandleID, 0, payload); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if err := mount.Flush(handle.HandleID); err != nil {
		t.Fatal(err)
	}
	if err := mount.Close(handle.HandleID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if len(mount.Snapshot().Writeback) == 0 {
			if elapsed := time.Since(started); elapsed < 1500*time.Millisecond {
				t.Fatalf("capped upload finished in %s, want >= 1.5s", elapsed)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("capped writeback did not finish")
}

func TestWritebackConflictWhenRemoteChanged(t *testing.T) {
	client := &gatedClient{fakeClient: newFakeClient()}
	client.setWriteErr(errors.New("remote down"))
	mount, _ := newWritebackMount(t, client)

	handle, err := mount.OpenWrite("/README.md", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mount.Write(handle.HandleID, 0, []byte("local")); err != nil {
		t.Fatal(err)
	}
	if err := mount.Flush(handle.HandleID); err != nil {
		t.Fatal(err)
	}
	waitWriteback(t, mount, func(entries []WritebackSnapshot) bool {
		return len(entries) == 1 && entries[0].State == WritebackFailed
	})

	client.setNode(4, func(node protocol.NodeInfo) protocol.NodeInfo {
		node.Size = 99
		node.ModTime = "changed"
		return node
	})
	client.setWriteErr(nil)
	mount.KickWriteback()
	entries := waitWriteback(t, mount, func(entries []WritebackSnapshot) bool {
		return len(entries) == 1 && entries[0].State == WritebackConflict
	})
	if !strings.Contains(entries[0].Error, "remote changed") && entries[0].State != WritebackConflict {
		t.Fatalf("conflict entry = %+v", entries[0])
	}
	if got := string(client.fileBytes(4)); got != "readme.md" {
		t.Fatalf("conflict overwrote remote: %q", got)
	}
}

func TestWritebackCrashRecoveryFromDisk(t *testing.T) {
	client := &gatedClient{fakeClient: newFakeClient()}
	client.setWriteErr(errors.New("remote down"))
	dir := t.TempDir()
	first := New(client, Options{RootNodeID: 1, WritebackDir: dir, PathCacheTTL: time.Minute, WritebackLog: func(string) {}})
	t.Cleanup(first.Stop)
	handle, err := first.OpenWrite("/README.md", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.Write(handle.HandleID, 0, []byte("recovered")); err != nil {
		t.Fatal(err)
	}
	if err := first.Flush(handle.HandleID); err != nil {
		t.Fatal(err)
	}
	waitWriteback(t, first, func(entries []WritebackSnapshot) bool {
		return len(entries) == 1
	})
	first.Stop()

	if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err != nil {
		t.Fatalf("manifest missing after stop: %v", err)
	}

	restoredClient := newFakeClient()
	second := New(restoredClient, Options{RootNodeID: 1, WritebackDir: dir, PathCacheTTL: time.Minute, WritebackLog: func(string) {}})
	t.Cleanup(second.Stop)
	waitWriteback(t, second, func(entries []WritebackSnapshot) bool { return len(entries) == 0 })
	if got := string(restoredClient.fileBytes(4)); got != "recovered" {
		t.Fatalf("recovered remote bytes = %q, want recovered", got)
	}
}

func TestWritebackCloseSucceedsWhenRemoteCloseFails(t *testing.T) {
	client := &gatedClient{fakeClient: newFakeClient()}
	client.setCloseErr(errors.New("remote down"))
	mount, _ := newWritebackMount(t, client)

	handle, err := mount.OpenWrite("/README.md", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mount.Write(handle.HandleID, 0, []byte("keep")); err != nil {
		t.Fatal(err)
	}
	if err := mount.Close(handle.HandleID); err != nil {
		t.Fatalf("Close() error = %v, want local success", err)
	}
}

func TestWritebackDisabledKeepsImmediateRemoteWrites(t *testing.T) {
	client := newFakeClient()
	mount := New(client, Options{RootNodeID: 1})
	handle, err := mount.OpenWrite("/README.md", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mount.Write(handle.HandleID, 0, []byte("sync")); err != nil {
		t.Fatal(err)
	}
	if err := mount.Flush(handle.HandleID); err != nil {
		t.Fatal(err)
	}
	if got := string(client.fileBytes(4)); got != "sync" {
		t.Fatalf("immediate remote bytes = %q", got)
	}
	if len(mount.Snapshot().Writeback) != 0 {
		t.Fatalf("writeback entries without WritebackDir: %+v", mount.Snapshot().Writeback)
	}
}
