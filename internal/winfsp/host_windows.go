//go:build windows

package winfsp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/winfsp/cgofuse/fuse"
)

const invalidFuseHandle = ^uint64(0)

type fuseFileSystem struct {
	fuse.FileSystemBase
	callbacks *Callbacks
}

func newFuseFileSystem(callbacks *Callbacks) *fuseFileSystem {
	return &fuseFileSystem{callbacks: callbacks}
}

func (fs *fuseFileSystem) Statfs(_ string, stat *fuse.Statfs_t) int {
	const (
		blockSize   = 4096
		virtualSize = uint64(1) << 40
	)
	stat.Bsize = blockSize
	stat.Frsize = blockSize
	stat.Blocks = virtualSize / blockSize
	stat.Bfree = stat.Blocks
	stat.Bavail = stat.Blocks
	stat.Files = 1 << 32
	stat.Ffree = stat.Files
	stat.Favail = stat.Files
	stat.Namemax = 255
	return 0
}

func (fs *fuseFileSystem) Access(path string, _ uint32) int {
	_, status := fs.callbacks.GetFileInfo(path)
	return fuseErrno(status)
}

func (fs *fuseFileSystem) Getattr(path string, stat *fuse.Stat_t, handleID uint64) int {
	var (
		info   FileInfo
		status NTStatus
	)
	if handleID != invalidFuseHandle {
		info, status = fs.callbacks.GetHandleInfo(handleID)
	} else {
		info, status = fs.callbacks.GetFileInfo(path)
	}
	if status != StatusSuccess {
		return fuseErrno(status)
	}
	fillFuseStat(stat, info)
	return 0
}

func (fs *fuseFileSystem) Getpath(path string, handleID uint64) (int, string) {
	var (
		info   FileInfo
		status NTStatus
	)
	if handleID != invalidFuseHandle {
		info, status = fs.callbacks.GetHandleInfo(handleID)
	} else {
		info, status = fs.callbacks.GetFileInfo(path)
	}
	if status != StatusSuccess {
		return fuseErrno(status), ""
	}
	return 0, info.Path
}

func (fs *fuseFileSystem) Create(path string, flags int, _ uint32) (int, uint64) {
	if _, status := fs.callbacks.GetFileInfo(path); status == StatusSuccess {
		if flags&fuse.O_EXCL != 0 {
			return -fuse.EEXIST, invalidFuseHandle
		}
		result, openStatus := fs.callbacks.OpenWrite(path, flags&fuse.O_TRUNC != 0)
		if openStatus != StatusSuccess {
			return fuseErrno(openStatus), invalidFuseHandle
		}
		return 0, result.HandleID
	} else if status != StatusObjectNameNotFound && status != StatusObjectPathNotFound {
		return fuseErrno(status), invalidFuseHandle
	}
	result, status := fs.callbacks.CreateWritable(path, false)
	if status != StatusSuccess {
		return fuseErrno(status), invalidFuseHandle
	}
	return 0, result.HandleID
}

func (fs *fuseFileSystem) Open(path string, flags int) (int, uint64) {
	var (
		result OpenResult
		status NTStatus
	)
	writable := flags&fuse.O_ACCMODE != fuse.O_RDONLY
	if writable {
		result, status = fs.callbacks.OpenWrite(path, flags&fuse.O_TRUNC != 0)
	} else {
		result, status = fs.callbacks.Open(path)
	}
	if status != StatusSuccess {
		return fuseErrno(status), invalidFuseHandle
	}
	return 0, result.HandleID
}

func (fs *fuseFileSystem) Read(_ string, buff []byte, offset int64, handleID uint64) int {
	data, _, status := fs.callbacks.Read(handleID, offset, uint32(len(buff)))
	if status != StatusSuccess {
		return fuseErrno(status)
	}
	return copy(buff, data)
}

func (fs *fuseFileSystem) Write(_ string, buff []byte, offset int64, handleID uint64) int {
	result, status := fs.callbacks.WriteData(handleID, offset, buff)
	if status != StatusSuccess {
		return fuseErrno(status)
	}
	return result.BytesWritten
}

func (fs *fuseFileSystem) Flush(_ string, handleID uint64) int {
	return fuseErrno(fs.callbacks.FlushData(handleID))
}

func (fs *fuseFileSystem) Fsync(_ string, _ bool, handleID uint64) int {
	return fuseErrno(fs.callbacks.FlushData(handleID))
}

func (fs *fuseFileSystem) Truncate(path string, size int64, handleID uint64) int {
	if handleID != invalidFuseHandle {
		_, status := fs.callbacks.Truncate(handleID, size)
		return fuseErrno(status)
	}
	result, status := fs.callbacks.OpenWrite(path, false)
	if status != StatusSuccess {
		return fuseErrno(status)
	}
	_, truncateStatus := fs.callbacks.Truncate(result.HandleID, size)
	closeStatus := fs.callbacks.Close(result.HandleID)
	if truncateStatus != StatusSuccess {
		return fuseErrno(truncateStatus)
	}
	return fuseErrno(closeStatus)
}

func (fs *fuseFileSystem) Release(_ string, handleID uint64) int {
	return fuseErrno(fs.callbacks.Close(handleID))
}

func (fs *fuseFileSystem) Unlink(path string) int {
	result, status := fs.callbacks.Open(path)
	if status != StatusSuccess {
		return fuseErrno(status)
	}
	deleteStatus := fs.callbacks.SetDeleteOnCloseData(result.HandleID, true)
	closeStatus := fs.callbacks.Close(result.HandleID)
	if deleteStatus != StatusSuccess {
		return fuseErrno(deleteStatus)
	}
	return fuseErrno(closeStatus)
}

func (fs *fuseFileSystem) Rename(oldPath, newPath string) int {
	_, status := fs.callbacks.RenamePaths(oldPath, newPath, true)
	return fuseErrno(status)
}

func (fs *fuseFileSystem) Mkdir(path string, _ uint32) int {
	_, status := fs.callbacks.CreateDirectory(path)
	return fuseErrno(status)
}

func (fs *fuseFileSystem) Rmdir(path string) int {
	return fuseErrno(fs.callbacks.RemoveDirectory(path))
}

func (fs *fuseFileSystem) Opendir(path string) (int, uint64) {
	result, status := fs.callbacks.OpenDirectory(path)
	if status != StatusSuccess {
		return fuseErrno(status), invalidFuseHandle
	}
	return 0, result.HandleID
}

func (fs *fuseFileSystem) Readdir(
	path string,
	fill func(name string, stat *fuse.Stat_t, offset int64) bool,
	offset int64,
	handleID uint64,
) int {
	if offset < 0 {
		return -fuse.EINVAL
	}
	if offset == 0 {
		var stat fuse.Stat_t
		if status := fs.Getattr(path, &stat, invalidFuseHandle); status != 0 {
			return status
		}
		if !fill(".", &stat, 1) {
			return 0
		}
		offset = 1
	}
	if offset == 1 {
		var stat fuse.Stat_t
		if status := fs.Getattr(path, &stat, invalidFuseHandle); status != 0 {
			return status
		}
		if !fill("..", &stat, 2) {
			return 0
		}
		offset = 2
	}

	cookie := uint64(offset - 2)
	for {
		requested := cookie
		page, status := fs.callbacks.ReadDirectory(handleID, cookie, 256)
		if status != StatusSuccess {
			return fuseErrno(status)
		}
		for i := range page.Entries {
			entry := page.Entries[i]
			var stat fuse.Stat_t
			fillFuseStat(&stat, entry)
			cookie++
			if !fill(entry.Name, &stat, int64(cookie)+2) {
				return 0
			}
		}
		if page.EOF {
			return 0
		}
		if page.NextCookie <= requested {
			return -fuse.EIO
		}
		cookie = page.NextCookie
	}
}

func (fs *fuseFileSystem) Releasedir(_ string, handleID uint64) int {
	return fuseErrno(fs.callbacks.Close(handleID))
}

func (fs *fuseFileSystem) Fsyncdir(_ string, _ bool, _ uint64) int {
	return 0
}

func fillFuseStat(stat *fuse.Stat_t, info FileInfo) {
	mode := info.Mode & 0777
	if mode == 0 {
		if info.IsDirectory {
			mode = 0755
		} else {
			mode = 0644
		}
	}
	if info.IsDirectory {
		stat.Mode = fuse.S_IFDIR | mode
		stat.Nlink = 2
	} else {
		stat.Mode = fuse.S_IFREG | mode
		stat.Nlink = 1
	}
	stat.Ino = info.NodeID
	stat.Size = info.Size
	stat.Blksize = 4096
	stat.Blocks = (info.Size + 511) / 512
	if modified, err := time.Parse(time.RFC3339Nano, info.ModTime); err == nil {
		ts := fuse.NewTimespec(modified)
		stat.Atim = ts
		stat.Mtim = ts
		stat.Ctim = ts
		stat.Birthtim = ts
	}
}

func fuseErrno(status NTStatus) int {
	switch status {
	case StatusSuccess:
		return 0
	case StatusObjectNameNotFound, StatusObjectPathNotFound:
		return -fuse.ENOENT
	case StatusObjectNameCollision:
		return -fuse.EEXIST
	case StatusAccessDenied:
		return -fuse.EACCES
	case StatusInvalidHandle:
		return -fuse.EBADF
	case StatusFileIsADirectory:
		return -fuse.EISDIR
	case StatusNotADirectory:
		return -fuse.ENOTDIR
	case StatusDirectoryNotEmpty:
		return -fuse.ENOTEMPTY
	case StatusNotSupported:
		return -fuse.ENOSYS
	default:
		return -fuse.EIO
	}
}

func runHost(ctx context.Context, h *Host) error {
	if h.config.MountPoint == "" {
		return fmt.Errorf("winfsp mount point is required")
	}
	if normalizeRequestedBackend(h.config.Backend) == "dispatcher-v1" {
		binding, err := Probe(h.config)
		h.SetBinding(binding)
		if err != nil {
			return err
		}
		return runDispatcherHostV1(ctx, h)
	}
	return runCgofuseHost(ctx, h)
}

func runCgofuseHost(ctx context.Context, h *Host) error {
	fileSystem := newFuseFileSystem(h.callbacks)
	nativeHost := fuse.NewFileSystemHost(fileSystem)
	nativeHost.SetCapCaseInsensitive(true)
	nativeHost.SetCapReaddirPlus(true)
	nativeHost.SetCapDeleteAccess(false)

	opts := []string{"-o", "volname=devmount"}
	if h.config.VolumePrefix != "" {
		prefix := normalizeVolumePrefix(h.config.VolumePrefix)
		opts = append(opts, "-o", "VolumePrefix="+prefix)
	}
	if h.config.DebugLog {
		opts = append(opts, "-d")
	}

	result := make(chan error, 1)
	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				result <- fmt.Errorf("winfsp mount failed: %v", recovered)
			}
		}()
		if !nativeHost.Mount(h.config.MountPoint, opts) {
			result <- fmt.Errorf("winfsp mount failed for %s", h.config.MountPoint)
			return
		}
		result <- nil
	}()

	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		if !nativeHost.Unmount() {
			select {
			case err := <-result:
				return err
			case <-time.After(5 * time.Second):
				return fmt.Errorf("winfsp unmount timed out for %s", h.config.MountPoint)
			}
		}
		select {
		case err := <-result:
			return err
		case <-time.After(10 * time.Second):
			return fmt.Errorf("winfsp dispatcher did not stop for %s", h.config.MountPoint)
		}
	}
}

func normalizeVolumePrefix(prefix string) string {
	if strings.HasPrefix(prefix, `\\`) {
		return prefix
	}
	prefix = strings.Trim(prefix, `\`)
	if !strings.Contains(prefix, `\`) {
		prefix += `\share`
	}
	return `\\` + prefix
}
