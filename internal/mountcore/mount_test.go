package mountcore

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"developer-mount/internal/clientcore"
	"developer-mount/internal/protocol"
)

type fakeClient struct {
	mu                sync.Mutex
	nodes             map[uint64]protocol.NodeInfo
	children          map[uint64][]protocol.DirEntry
	lookupCount       int
	getAttrCount      int
	openDirCount      int
	readDirCount      int
	openReadCount     int
	readCount         int
	closeHandleCount  int
	closedHandles     []uint64
	nextDirCursorID   uint64
	nextHandleID      uint64
	fileData          map[uint64][]byte
	dirCursorToNodeID map[uint64]uint64
	handleToNodeID    map[uint64]uint64
	deleteOnClose     map[uint64]bool
}

func newFakeClient() *fakeClient {
	nodes := map[uint64]protocol.NodeInfo{1: {NodeID: 1, ParentNodeID: 1, Name: "", FileType: protocol.FileTypeDirectory}, 2: {NodeID: 2, ParentNodeID: 1, Name: "src", FileType: protocol.FileTypeDirectory}, 3: {NodeID: 3, ParentNodeID: 2, Name: "main.go", FileType: protocol.FileTypeFile, Size: 12}, 4: {NodeID: 4, ParentNodeID: 1, Name: "README.md", FileType: protocol.FileTypeFile, Size: 9}}
	children := map[uint64][]protocol.DirEntry{1: {{NodeID: 2, Name: "src", FileType: protocol.FileTypeDirectory}, {NodeID: 4, Name: "README.md", FileType: protocol.FileTypeFile, Size: 9}}, 2: {{NodeID: 3, Name: "main.go", FileType: protocol.FileTypeFile, Size: 12}}}
	return &fakeClient{nodes: nodes, children: children, nextDirCursorID: 100, nextHandleID: 200, fileData: map[uint64][]byte{3: []byte("hello world!"), 4: []byte("readme.md")}, dirCursorToNodeID: map[uint64]uint64{}, handleToNodeID: map[uint64]uint64{}, deleteOnClose: map[uint64]bool{}}
}
func (f *fakeClient) Lookup(parentNodeID uint64, name string) (protocol.LookupResp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookupCount++
	for _, entry := range f.children[parentNodeID] {
		if strings.EqualFold(entry.Name, name) {
			return protocol.LookupResp{Entry: f.nodes[entry.NodeID]}, nil
		}
	}
	return protocol.LookupResp{}, fmt.Errorf("%s: not found", protocol.ErrNotFound)
}
func (f *fakeClient) GetAttr(nodeID uint64) (protocol.GetAttrResp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getAttrCount++
	node, ok := f.nodes[nodeID]
	if !ok {
		return protocol.GetAttrResp{}, fmt.Errorf("%s: not found", protocol.ErrNotFound)
	}
	return protocol.GetAttrResp{Entry: node}, nil
}
func (f *fakeClient) OpenDir(nodeID uint64) (protocol.OpenDirResp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openDirCount++
	f.nextDirCursorID++
	f.dirCursorToNodeID[f.nextDirCursorID] = nodeID
	return protocol.OpenDirResp{DirCursorID: f.nextDirCursorID}, nil
}
func (f *fakeClient) ReadDir(dirCursorID uint64, cookie uint64, maxEntries uint32) (protocol.ReadDirResp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readDirCount++
	nodeID := f.dirCursorToNodeID[dirCursorID]
	entries := f.children[nodeID]
	start := int(cookie)
	if start >= len(entries) {
		return protocol.ReadDirResp{EOF: true, NextCookie: cookie}, nil
	}
	end := start + int(maxEntries)
	if end > len(entries) {
		end = len(entries)
	}
	page := entries[start:end]
	return protocol.ReadDirResp{Entries: page, NextCookie: uint64(end), EOF: end >= len(entries)}, nil
}

func (f *fakeClient) CloseDir(dirCursorID uint64) (protocol.CloseDirResp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.dirCursorToNodeID, dirCursorID)
	return protocol.CloseDirResp{Closed: true}, nil
}
func (f *fakeClient) OpenRead(nodeID uint64) (protocol.OpenResp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.openReadLocked(nodeID)
}

func (f *fakeClient) openReadLocked(nodeID uint64) (protocol.OpenResp, error) {
	f.openReadCount++
	f.nextHandleID++
	f.handleToNodeID[f.nextHandleID] = nodeID
	return protocol.OpenResp{HandleID: f.nextHandleID, Size: f.nodes[nodeID].Size}, nil
}
func (f *fakeClient) Read(handleID uint64, offset int64, length uint32) (protocol.ReadResp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readCount++
	nodeID := f.handleToNodeID[handleID]
	data := f.fileData[nodeID]
	if offset >= int64(len(data)) {
		return protocol.ReadResp{Offset: offset, EOF: true}, nil
	}
	start := int(offset)
	end := start + int(length)
	if end > len(data) {
		end = len(data)
	}
	return protocol.ReadResp{Data: data[start:end], Offset: offset, EOF: end >= len(data)}, nil
}
func (f *fakeClient) CloseHandle(handleID uint64) (protocol.CloseResp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closeHandleCount++
	f.closedHandles = append(f.closedHandles, handleID)
	if f.deleteOnClose[handleID] {
		nodeID := f.handleToNodeID[handleID]
		node := f.nodes[nodeID]
		remaining := f.children[node.ParentNodeID][:0]
		for _, entry := range f.children[node.ParentNodeID] {
			if entry.NodeID != nodeID {
				remaining = append(remaining, entry)
			}
		}
		f.children[node.ParentNodeID] = remaining
		delete(f.nodes, nodeID)
		delete(f.fileData, nodeID)
	}
	delete(f.deleteOnClose, handleID)
	delete(f.handleToNodeID, handleID)
	return protocol.CloseResp{Closed: true}, nil
}
func (f *fakeClient) OpenWrite(nodeID uint64, truncate bool) (protocol.OpenResp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if truncate {
		f.fileData[nodeID] = nil
		node := f.nodes[nodeID]
		node.Size = 0
		f.nodes[nodeID] = node
	}
	return f.openReadLocked(nodeID)
}
func (f *fakeClient) Create(parentNodeID uint64, name string, overwrite bool) (protocol.CreateResp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, entry := range f.children[parentNodeID] {
		if strings.EqualFold(entry.Name, name) {
			if !overwrite {
				return protocol.CreateResp{}, fmt.Errorf("%s: already exists", protocol.ErrAlreadyExists)
			}
			node := f.nodes[entry.NodeID]
			f.fileData[entry.NodeID] = nil
			node.Size = 0
			f.nodes[entry.NodeID] = node
			f.nextHandleID++
			f.handleToNodeID[f.nextHandleID] = entry.NodeID
			return protocol.CreateResp{Entry: node, HandleID: f.nextHandleID}, nil
		}
	}
	nodeID := uint64(len(f.nodes) + 1)
	for f.nodes[nodeID].NodeID != 0 {
		nodeID++
	}
	node := protocol.NodeInfo{NodeID: nodeID, ParentNodeID: parentNodeID, Name: name, FileType: protocol.FileTypeFile, Mode: 0644}
	f.nodes[nodeID] = node
	f.children[parentNodeID] = append(f.children[parentNodeID], protocol.DirEntry{NodeID: nodeID, Name: name, FileType: protocol.FileTypeFile})
	f.fileData[nodeID] = nil
	f.nextHandleID++
	f.handleToNodeID[f.nextHandleID] = nodeID
	return protocol.CreateResp{Entry: node, HandleID: f.nextHandleID}, nil
}
func (f *fakeClient) Write(handleID uint64, offset int64, data []byte) (protocol.WriteResp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	nodeID := f.handleToNodeID[handleID]
	current := f.fileData[nodeID]
	end := int(offset) + len(data)
	if end > len(current) {
		current = append(current, make([]byte, end-len(current))...)
	}
	copy(current[int(offset):], data)
	f.fileData[nodeID] = current
	node := f.nodes[nodeID]
	node.Size = int64(len(current))
	f.nodes[nodeID] = node
	return protocol.WriteResp{BytesWritten: len(data), NewSize: int64(len(current))}, nil
}
func (f *fakeClient) Flush(handleID uint64) (protocol.FlushResp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if nodeID, ok := f.handleToNodeID[handleID]; ok {
		node := f.nodes[nodeID]
		node.ModTime = time.Now().UTC().Format(time.RFC3339Nano)
		f.nodes[nodeID] = node
	}
	return protocol.FlushResp{Flushed: true}, nil
}
func (f *fakeClient) Truncate(handleID uint64, size int64) (protocol.TruncateResp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	nodeID := f.handleToNodeID[handleID]
	current := f.fileData[nodeID]
	if int(size) < len(current) {
		current = current[:size]
	} else if int(size) > len(current) {
		current = append(current, make([]byte, int(size)-len(current))...)
	}
	f.fileData[nodeID] = current
	node := f.nodes[nodeID]
	node.Size = size
	f.nodes[nodeID] = node
	return protocol.TruncateResp{Size: size}, nil
}
func (f *fakeClient) SetDeleteOnClose(handleID uint64, enabled bool) (protocol.SetDeleteOnCloseResp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleteOnClose[handleID] = enabled
	return protocol.SetDeleteOnCloseResp{DeleteOnClose: enabled}, nil
}
func (f *fakeClient) Rename(srcParentNodeID uint64, srcName string, dstParentNodeID uint64, dstName string, replace bool) (protocol.RenameResp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var nodeID uint64
	remaining := f.children[srcParentNodeID][:0]
	for _, entry := range f.children[srcParentNodeID] {
		if strings.EqualFold(entry.Name, srcName) {
			nodeID = entry.NodeID
			continue
		}
		remaining = append(remaining, entry)
	}
	f.children[srcParentNodeID] = remaining
	if replace {
		dstRemaining := f.children[dstParentNodeID][:0]
		for _, entry := range f.children[dstParentNodeID] {
			if strings.EqualFold(entry.Name, dstName) {
				delete(f.nodes, entry.NodeID)
				delete(f.fileData, entry.NodeID)
				continue
			}
			dstRemaining = append(dstRemaining, entry)
		}
		f.children[dstParentNodeID] = dstRemaining
	}
	node := f.nodes[nodeID]
	node.ParentNodeID = dstParentNodeID
	node.Name = dstName
	f.nodes[nodeID] = node
	f.children[dstParentNodeID] = append(f.children[dstParentNodeID], protocol.DirEntry{NodeID: nodeID, Name: dstName, FileType: node.FileType, Size: node.Size, ModTime: node.ModTime})
	return protocol.RenameResp{Entry: node}, nil
}

func (f *fakeClient) CreateDirectory(parentNodeID uint64, name string) (protocol.CreateDirResp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, entry := range f.children[parentNodeID] {
		if strings.EqualFold(entry.Name, name) {
			return protocol.CreateDirResp{}, fmt.Errorf("%s: already exists", protocol.ErrAlreadyExists)
		}
	}
	nodeID := uint64(len(f.nodes) + 1)
	for f.nodes[nodeID].NodeID != 0 {
		nodeID++
	}
	node := protocol.NodeInfo{NodeID: nodeID, ParentNodeID: parentNodeID, Name: name, FileType: protocol.FileTypeDirectory, Mode: 0755}
	f.nodes[nodeID] = node
	f.children[parentNodeID] = append(f.children[parentNodeID], protocol.DirEntry{NodeID: nodeID, Name: name, FileType: protocol.FileTypeDirectory, Mode: 0755})
	return protocol.CreateDirResp{Entry: node}, nil
}

func (f *fakeClient) RemoveDirectory(parentNodeID uint64, name string) (protocol.RemoveDirResp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	remaining := f.children[parentNodeID][:0]
	var removed uint64
	for _, entry := range f.children[parentNodeID] {
		if entry.Name == name && entry.FileType == protocol.FileTypeDirectory {
			removed = entry.NodeID
			continue
		}
		remaining = append(remaining, entry)
	}
	if removed == 0 || len(f.children[removed]) != 0 {
		return protocol.RemoveDirResp{}, fmt.Errorf("%s: directory not empty or not found", protocol.ErrDirectoryNotEmpty)
	}
	f.children[parentNodeID] = remaining
	delete(f.children, removed)
	delete(f.nodes, removed)
	return protocol.RemoveDirResp{Removed: true}, nil
}

func TestLookupAndGetAttrUsePathCache(t *testing.T) {
	client := newFakeClient()
	mount := New(client, Options{RootNodeID: 1, VolumeName: "workspace", ReadOnly: true})
	info, err := mount.Lookup(`\\src\\main.go`)
	if err != nil {
		t.Fatalf("Lookup() error = %v", err)
	}
	if info.Path != "/src/main.go" || info.NodeID != 3 {
		t.Fatalf("Lookup() = %+v", info)
	}
	if client.lookupCount != 2 {
		t.Fatalf("lookupCount = %d, want 2", client.lookupCount)
	}
	info, err = mount.GetAttr(`/src/main.go`)
	if err != nil {
		t.Fatalf("GetAttr() error = %v", err)
	}
	if info.Size != 12 || info.IsDirectory {
		t.Fatalf("GetAttr() = %+v", info)
	}
	if client.lookupCount != 2 {
		t.Fatalf("lookupCount changed = %d, want cached 2", client.lookupCount)
	}
	if client.getAttrCount != 1 {
		t.Fatalf("getAttrCount = %d, want 1", client.getAttrCount)
	}
}

func TestOpenUsesLookedUpNodeAndAuthoritativeSize(t *testing.T) {
	client := newFakeClient()
	mount := New(client, Options{RootNodeID: 1, PathCacheTTL: time.Minute})
	info, err := mount.Lookup("/README.md")
	if err != nil {
		t.Fatal(err)
	}
	node := client.nodes[info.NodeID]
	node.Size = 123
	client.nodes[info.NodeID] = node
	h, err := mount.Open("/README.md")
	if err != nil || h.Info.Size != 123 {
		t.Fatalf("open size %d error %v", h.Info.Size, err)
	}
	if _, err := mount.OpenDirectory("/"); err != nil {
		t.Fatal(err)
	}
	if client.getAttrCount != 0 || client.lookupCount != 1 {
		t.Fatalf("getattr=%d lookup=%d", client.getAttrCount, client.lookupCount)
	}
}

func TestWritableMountSaveFlow(t *testing.T) {
	client := newFakeClient()
	mount := New(client, Options{RootNodeID: 1, VolumeName: "workspace", ReadOnly: false})
	handle, err := mount.Create("/draft.tmp", false)
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	write, err := mount.Write(handle.HandleID, 0, []byte("hello world"))
	if err != nil || write.NewSize != 11 {
		t.Fatalf("Write() = %+v error=%v", write, err)
	}
	if err := mount.Flush(handle.HandleID); err != nil {
		t.Fatalf("Flush() error = %v", err)
	}
	if size, err := mount.Truncate(handle.HandleID, 5); err != nil || size != 5 {
		t.Fatalf("Truncate() size=%d error=%v", size, err)
	}
	if err := mount.Close(handle.HandleID); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	info, err := mount.Rename("/draft.tmp", "/saved.txt", true)
	if err != nil || info.Name != "saved.txt" {
		t.Fatalf("Rename() info=%+v error=%v", info, err)
	}
}

func TestWritableMountDirectoryLifecycle(t *testing.T) {
	client := newFakeClient()
	mount := New(client, Options{RootNodeID: 1, VolumeName: "workspace", ReadOnly: false})
	info, err := mount.CreateDirectory("/generated")
	if err != nil {
		t.Fatalf("CreateDirectory() error = %v", err)
	}
	if !info.IsDirectory || info.Name != "generated" {
		t.Fatalf("CreateDirectory() = %+v", info)
	}
	if err := mount.RemoveDirectory("/generated"); err != nil {
		t.Fatalf("RemoveDirectory() error = %v", err)
	}
	if _, err := mount.Lookup("/generated"); err == nil {
		t.Fatal("Lookup() after RemoveDirectory succeeded, want error")
	}
}

func TestWritableMountRenameUpdatesOpenHandleAndDeleteInvalidatesCache(t *testing.T) {
	client := newFakeClient()
	mount := New(client, Options{RootNodeID: 1, VolumeName: "workspace", ReadOnly: false})
	handle, err := mount.OpenWrite("/README.md", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mount.Rename("/readme.md", "/renamed.md", false); err != nil {
		t.Fatalf("Rename() error = %v", err)
	}
	info, err := mount.GetHandleInfo(handle.HandleID)
	if err != nil {
		t.Fatal(err)
	}
	if info.Path != "/renamed.md" || info.Name != "renamed.md" {
		t.Fatalf("renamed handle info = %+v", info)
	}
	if err := mount.SetDeleteOnClose(handle.HandleID, true); err != nil {
		t.Fatal(err)
	}
	if err := mount.Close(handle.HandleID); err != nil {
		t.Fatal(err)
	}
	if _, err := mount.Lookup("/renamed.md"); err == nil {
		t.Fatal("Lookup() returned a cached entry after delete-on-close")
	}
}

func TestMountApplyRecoveryUpdatesFileAndDirectoryHandles(t *testing.T) {
	client := newFakeClient()
	mount := New(client, Options{RootNodeID: 1, ReadOnly: false})
	fileHandle, err := mount.OpenWrite("/README.md", false)
	if err != nil {
		t.Fatal(err)
	}
	dirHandle, err := mount.OpenDirectory("/src")
	if err != nil {
		t.Fatal(err)
	}
	mount.ApplyRecovery(clientcore.RecoveryReport{
		Handles: []protocol.RecoverHandleResult{{
			PreviousHandleID: fileHandle.RemoteHandleID,
			HandleID:         900,
			NodeID:           fileHandle.Info.NodeID,
			Size:             12,
		}},
		DirCursors: []protocol.RecoverDirCursorResult{{
			PreviousDirCursorID: dirHandle.RemoteCursorID,
			DirCursorID:         901,
			NodeID:              dirHandle.Info.NodeID,
		}},
	})
	snapshot := mount.Snapshot()
	if len(snapshot.OpenFileHandles) != 1 || snapshot.OpenFileHandles[0].RemoteHandleID != 900 || snapshot.OpenFileHandles[0].Info.Size != 12 {
		t.Fatalf("recovered file handles = %+v", snapshot.OpenFileHandles)
	}
	if len(snapshot.OpenDirHandles) != 1 || snapshot.OpenDirHandles[0].RemoteCursorID != 901 {
		t.Fatalf("recovered directory handles = %+v", snapshot.OpenDirHandles)
	}
}

func TestOpenReadAndClose(t *testing.T) {
	client := newFakeClient()
	mount := New(client, Options{RootNodeID: 1, ReadOnly: true})
	handle, err := mount.Open(`/README.md`)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	if handle.HandleID == 0 || handle.RemoteHandleID == 0 || handle.Info.Path != "/README.md" {
		t.Fatalf("Open() = %+v", handle)
	}
	readResp, err := mount.Read(handle.HandleID, 0, 5)
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	if string(readResp.Data) != "readm" {
		t.Fatalf("Read().Data = %q, want %q", string(readResp.Data), "readm")
	}
	if err := mount.Close(handle.HandleID); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if client.closeHandleCount != 1 || len(client.closedHandles) != 1 {
		t.Fatalf("closed handles = %v", client.closedHandles)
	}
}
func TestOpenDirectoryReadDirectoryAndClose(t *testing.T) {
	client := newFakeClient()
	mount := New(client, Options{RootNodeID: 1, ReadOnly: true, ReadDirBatchSize: 1})
	handle, err := mount.OpenDirectory(`/`)
	if err != nil {
		t.Fatalf("OpenDirectory() error = %v", err)
	}
	page, err := mount.ReadDirectory(handle.HandleID, 0, 1)
	if err != nil {
		t.Fatalf("ReadDirectory() error = %v", err)
	}
	if len(page.Entries) != 1 || page.Entries[0].Path != "/src" || page.EOF {
		t.Fatalf("ReadDirectory() page = %+v", page)
	}
	if err := mount.Close(handle.HandleID); err != nil {
		t.Fatalf("Close(dir) error = %v", err)
	}
	if client.closeHandleCount != 0 {
		t.Fatalf("directory close should not call remote close, got %d", client.closeHandleCount)
	}
}
func TestOpenDirectoryRejectsFileAndOpenRejectsDirectory(t *testing.T) {
	client := newFakeClient()
	mount := New(client, Options{RootNodeID: 1, ReadOnly: true})
	if _, err := mount.OpenDirectory(`/README.md`); err != ErrNotDirectory {
		t.Fatalf("OpenDirectory(file) error = %v, want %v", err, ErrNotDirectory)
	}
	if _, err := mount.Open(`/src`); err != ErrIsDirectory {
		t.Fatalf("Open(directory) error = %v, want %v", err, ErrIsDirectory)
	}
}
