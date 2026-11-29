//go:build windows

package winfsp

import (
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
