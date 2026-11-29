//go:build windows

package winfsp

import (
	"fmt"
	"testing"

	"developer-mount/internal/mountcore"
	"developer-mount/internal/protocol"
	adapterpkg "developer-mount/internal/winfsp/adapter"
	"github.com/winfsp/cgofuse/fuse"
)

type hostWritableClient struct {
	callbackFakeClient
	openWriteCalls int
	createCalls    int
	truncateOpen   bool
	deleteOnClose  bool
}

func (c *hostWritableClient) Create(parentNodeID uint64, name string, _ bool) (protocol.CreateResp, error) {
	c.createCalls++
	return protocol.CreateResp{
		Entry:    protocol.NodeInfo{NodeID: 4, ParentNodeID: parentNodeID, Name: name, FileType: protocol.FileTypeFile},
		HandleID: 21,
	}, nil
}
func (c *hostWritableClient) OpenWrite(_ uint64, truncate bool) (protocol.OpenResp, error) {
	c.openWriteCalls++
	c.truncateOpen = truncate
	return protocol.OpenResp{HandleID: 22, Size: 4}, nil
}
func (*hostWritableClient) Write(_ uint64, _ int64, data []byte) (protocol.WriteResp, error) {
	return protocol.WriteResp{BytesWritten: len(data), NewSize: int64(len(data))}, nil
}
func (*hostWritableClient) Flush(uint64) (protocol.FlushResp, error) {
	return protocol.FlushResp{Flushed: true}, nil
}
func (*hostWritableClient) Truncate(_ uint64, size int64) (protocol.TruncateResp, error) {
	return protocol.TruncateResp{Size: size}, nil
}
func (c *hostWritableClient) SetDeleteOnClose(_ uint64, enabled bool) (protocol.SetDeleteOnCloseResp, error) {
	c.deleteOnClose = enabled
	return protocol.SetDeleteOnCloseResp{DeleteOnClose: enabled}, nil
}
func (*hostWritableClient) Rename(_ uint64, _ string, _ uint64, _ string, _ bool) (protocol.RenameResp, error) {
	return protocol.RenameResp{}, nil
}
func (*hostWritableClient) CreateDirectory(parentNodeID uint64, name string) (protocol.CreateDirResp, error) {
	return protocol.CreateDirResp{Entry: protocol.NodeInfo{NodeID: 5, ParentNodeID: parentNodeID, Name: name, FileType: protocol.FileTypeDirectory}}, nil
}
func (*hostWritableClient) RemoveDirectory(uint64, string) (protocol.RemoveDirResp, error) {
	return protocol.RemoveDirResp{Removed: true}, nil
}

func TestFuseFileSystemReadFlow(t *testing.T) {
	mount := mountcore.New(callbackFakeClient{}, mountcore.Options{RootNodeID: 1, ReadOnly: true})
	fs := newFuseFileSystem(NewCallbacks(adapterpkg.New(mount)))

	var stat fuse.Stat_t
	if status := fs.Getattr("/file.txt", &stat, invalidFuseHandle); status != 0 {
		t.Fatalf("Getattr() status = %d", status)
	}
	if stat.Mode&fuse.S_IFMT != fuse.S_IFREG || stat.Size != 4 {
		t.Fatalf("Getattr() stat = %+v", stat)
	}

	status, handleID := fs.Open("/file.txt", fuse.O_RDONLY)
	if status != 0 {
		t.Fatalf("Open() status = %d", status)
	}
	buffer := make([]byte, 4)
	if n := fs.Read("/file.txt", buffer, 0, handleID); n != 4 || string(buffer) != "data" {
		t.Fatalf("Read() = n=%d data=%q", n, buffer)
	}
	if status := fs.Release("/file.txt", handleID); status != 0 {
		t.Fatalf("Release() status = %d", status)
	}
}

type pagedDirClient struct {
	callbackFakeClient
	byCursor map[uint64][]string
}

func (c pagedDirClient) Lookup(parentNodeID uint64, name string) (protocol.LookupResp, error) {
	switch name {
	case "wide":
		return protocol.LookupResp{Entry: protocol.NodeInfo{NodeID: 10, ParentNodeID: parentNodeID, Name: name, FileType: protocol.FileTypeDirectory}}, nil
	case "small":
		return protocol.LookupResp{Entry: protocol.NodeInfo{NodeID: 11, ParentNodeID: parentNodeID, Name: name, FileType: protocol.FileTypeDirectory}}, nil
	default:
		return c.callbackFakeClient.Lookup(parentNodeID, name)
	}
}

func (c pagedDirClient) GetAttr(nodeID uint64) (protocol.GetAttrResp, error) {
	switch nodeID {
	case 10:
		return protocol.GetAttrResp{Entry: protocol.NodeInfo{NodeID: 10, Name: "wide", FileType: protocol.FileTypeDirectory}}, nil
	case 11:
		return protocol.GetAttrResp{Entry: protocol.NodeInfo{NodeID: 11, Name: "small", FileType: protocol.FileTypeDirectory}}, nil
	default:
		return c.callbackFakeClient.GetAttr(nodeID)
	}
}

func (c pagedDirClient) OpenDir(nodeID uint64) (protocol.OpenDirResp, error) {
	switch nodeID {
	case 10:
		return protocol.OpenDirResp{DirCursorID: 100}, nil
	case 11:
		return protocol.OpenDirResp{DirCursorID: 101}, nil
	default:
		return c.callbackFakeClient.OpenDir(nodeID)
	}
}

func (c pagedDirClient) ReadDir(cursorID uint64, cookie uint64, maxEntries uint32) (protocol.ReadDirResp, error) {
	names := c.byCursor[cursorID]
	if cookie > uint64(len(names)) {
		return protocol.ReadDirResp{NextCookie: cookie, EOF: true}, nil
	}
	end := cookie + uint64(maxEntries)
	if maxEntries == 0 || end > uint64(len(names)) {
		end = uint64(len(names))
	}
	page := make([]protocol.DirEntry, 0, end-cookie)
	for i := cookie; i < end; i++ {
		page = append(page, protocol.DirEntry{NodeID: 1000 + i, Name: names[i], FileType: protocol.FileTypeFile})
	}
	return protocol.ReadDirResp{Entries: page, NextCookie: end, EOF: end >= uint64(len(names))}, nil
}

func namesFor(n int) []string {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("f%04d", i)
	}
	return names
}

func readDirNames(t *testing.T, fs *fuseFileSystem, path string, offset int64) (int, []string) {
	t.Helper()
	status, handleID := fs.Opendir(path)
	if status != 0 {
		t.Fatalf("Opendir(%s) status = %d", path, status)
	}
	t.Cleanup(func() { _ = fs.Releasedir(path, handleID) })
	var names []string
	status = fs.Readdir(path, func(name string, _ *fuse.Stat_t, _ int64) bool {
		names = append(names, name)
		return true
	}, offset, handleID)
	return status, names
}

func TestFuseReaddirPagesPast256AndResumes(t *testing.T) {
	wide := namesFor(300)
	small := namesFor(3)
	client := pagedDirClient{byCursor: map[uint64][]string{100: wide, 101: small}}
	mount := mountcore.New(client, mountcore.Options{RootNodeID: 1, ReadOnly: true})
	fs := newFuseFileSystem(NewCallbacks(adapterpkg.New(mount)))

	status, names := readDirNames(t, fs, "/wide", 0)
	if status != 0 {
		t.Fatalf("Readdir(/wide) status = %d, names=%d", status, len(names))
	}
	if len(names) != len(wide)+2 || names[0] != "." || names[1] != ".." {
		t.Fatalf("Readdir(/wide) names = %d prefix=%v", len(names), names[:min(4, len(names))])
	}
	got := map[string]bool{}
	for _, name := range names[2:] {
		got[name] = true
	}
	for _, name := range wide {
		if !got[name] {
			t.Fatalf("Readdir(/wide) missing %s", name)
		}
	}

	status, rest := readDirNames(t, fs, "/wide", 2+256)
	if status != 0 {
		t.Fatalf("Readdir(/wide) resume status = %d", status)
	}
	if len(rest) != len(wide)-256 {
		t.Fatalf("Readdir(/wide) resume names = %d, want %d", len(rest), len(wide)-256)
	}
	for i, name := range rest {
		if name != wide[256+i] {
			t.Fatalf("resume[%d] = %s, want %s", i, name, wide[256+i])
		}
	}

	status, names = readDirNames(t, fs, "/small", 0)
	if status != 0 {
		t.Fatalf("Readdir(/small) status = %d", status)
	}
	if len(names) != 5 || names[0] != "." || names[1] != ".." || names[2] != small[0] || names[3] != small[1] || names[4] != small[2] {
		t.Fatalf("Readdir(/small) names = %v", names)
	}
	t.Logf("wide status=0 names=%d resume status=0 remaining=%d; small status=0 names=%v", len(wide)+2, len(wide)-256, names)
}

func TestFuseFileSystemReadDirProvidesStableOffsets(t *testing.T) {
	mount := mountcore.New(callbackFakeClient{}, mountcore.Options{RootNodeID: 1, ReadOnly: true})
	fs := newFuseFileSystem(NewCallbacks(adapterpkg.New(mount)))

	status, handleID := fs.Opendir("/dir")
	if status != 0 {
		t.Fatalf("Opendir() status = %d", status)
	}
	var names []string
	var offsets []int64
	status = fs.Readdir("/dir", func(name string, _ *fuse.Stat_t, offset int64) bool {
		names = append(names, name)
		offsets = append(offsets, offset)
		return true
	}, 0, handleID)
	if status != 0 {
		t.Fatalf("Readdir() status = %d", status)
	}
	if got, want := len(names), 3; got != want {
		t.Fatalf("Readdir() names = %v, want dot entries and file", names)
	}
	if names[0] != "." || names[1] != ".." || names[2] != "file.txt" {
		t.Fatalf("Readdir() names = %v", names)
	}
	if offsets[0] != 1 || offsets[1] != 2 || offsets[2] != 3 {
		t.Fatalf("Readdir() offsets = %v", offsets)
	}
	if status := fs.Releasedir("/dir", handleID); status != 0 {
		t.Fatalf("Releasedir() status = %d", status)
	}
	t.Logf("one-page names=%v offsets=%v", names, offsets)
}

func TestFuseCreatePreservesExistingFileWithoutTruncateAndUnlinkUsesReadHandle(t *testing.T) {
	client := &hostWritableClient{}
	mount := mountcore.New(client, mountcore.Options{RootNodeID: 1, ReadOnly: false})
	fs := newFuseFileSystem(NewCallbacks(adapterpkg.New(mount)))

	status, handleID := fs.Create("/file.txt", fuse.O_CREAT|fuse.O_RDWR, 0o644)
	if status != 0 || handleID == invalidFuseHandle {
		t.Fatalf("Create(existing) status=%d handle=%d", status, handleID)
	}
	if client.openWriteCalls != 1 || client.truncateOpen || client.createCalls != 0 {
		t.Fatalf("existing create calls: openWrite=%d truncate=%v create=%d", client.openWriteCalls, client.truncateOpen, client.createCalls)
	}
	if status := fs.Release("/file.txt", handleID); status != 0 {
		t.Fatalf("Release(existing) status=%d", status)
	}

	openWriteCalls := client.openWriteCalls
	if status := fs.Unlink("/file.txt"); status != 0 {
		t.Fatalf("Unlink() status=%d", status)
	}
	if client.openWriteCalls != openWriteCalls || !client.deleteOnClose {
		t.Fatalf("Unlink() openWriteCalls=%d deleteOnClose=%v", client.openWriteCalls, client.deleteOnClose)
	}
}

func TestFuseStatusAndVolumePrefixMapping(t *testing.T) {
	if got := fuseErrno(StatusObjectNameCollision); got != -fuse.EEXIST {
		t.Fatalf("fuseErrno(collision) = %d, want %d", got, -fuse.EEXIST)
	}
	if got := fuseErrno(StatusDirectoryNotEmpty); got != -fuse.ENOTEMPTY {
		t.Fatalf("fuseErrno(directory-not-empty) = %d, want %d", got, -fuse.ENOTEMPTY)
	}
	if got := normalizeVolumePrefix("devmount"); got != `\\devmount\share` {
		t.Fatalf("normalizeVolumePrefix() = %q", got)
	}
	if got := normalizeVolumePrefix(`\\devmount\workspace`); got != `\\devmount\workspace` {
		t.Fatalf("normalizeVolumePrefix(UNC) = %q", got)
	}
}
