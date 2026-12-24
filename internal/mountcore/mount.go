package mountcore

import (
	"errors"
	"fmt"
	"log"
	gopath "path"
	"sort"
	"strings"
	"sync"
	"time"

	"developer-mount/internal/clientcore"
	platformwindows "developer-mount/internal/platform/windows"
	"developer-mount/internal/protocol"
)

var (
	ErrInvalidHandle = errors.New("mountcore: invalid handle")
	ErrIsDirectory   = errors.New("mountcore: path is a directory")
	ErrNotDirectory  = errors.New("mountcore: path is not a directory")
	ErrReadOnly      = errors.New("mountcore: volume is read-only")
	ErrUnsupported   = errors.New("mountcore: client does not support write operations")
	ErrAlreadyExists = errors.New("mountcore: already exists")
	ErrStallTimeout  = errors.New("mountcore: stall timeout; remount required")
)

type ProtocolClient interface {
	Lookup(parentNodeID uint64, name string) (protocol.LookupResp, error)
	GetAttr(nodeID uint64) (protocol.GetAttrResp, error)
	OpenDir(nodeID uint64) (protocol.OpenDirResp, error)
	ReadDir(dirCursorID uint64, cookie uint64, maxEntries uint32) (protocol.ReadDirResp, error)
	CloseDir(dirCursorID uint64) (protocol.CloseDirResp, error)
	OpenRead(nodeID uint64) (protocol.OpenResp, error)
	Read(handleID uint64, offset int64, length uint32) (protocol.ReadResp, error)
	CloseHandle(handleID uint64) (protocol.CloseResp, error)
}

type WritableProtocolClient interface {
	Create(parentNodeID uint64, name string, overwrite bool) (protocol.CreateResp, error)
	OpenWrite(nodeID uint64, truncate bool) (protocol.OpenResp, error)
	Write(handleID uint64, offset int64, data []byte) (protocol.WriteResp, error)
	Flush(handleID uint64) (protocol.FlushResp, error)
	Truncate(handleID uint64, size int64) (protocol.TruncateResp, error)
	SetDeleteOnClose(handleID uint64, enabled bool) (protocol.SetDeleteOnCloseResp, error)
	Rename(srcParentNodeID uint64, srcName string, dstParentNodeID uint64, dstName string, replace bool) (protocol.RenameResp, error)
	CreateDirectory(parentNodeID uint64, name string) (protocol.CreateDirResp, error)
	RemoveDirectory(parentNodeID uint64, name string) (protocol.RemoveDirResp, error)
}

type Options struct {
	RootNodeID              uint64
	VolumeName              string
	ReadOnly                bool
	CaseSensitive           bool
	ReadDirBatchSize        uint32
	PathCacheTTL            time.Duration
	WritebackDir            string
	WritebackLog            func(string)
	WritebackBytesPerSecond int64
	NetworkVolume           bool
	OnNotify                func(path string, action uint32)
}

const (
	DeviceTypeDisk    = 7    // FILE_DEVICE_DISK
	DeviceTypeNetwork = 0x14 // FILE_DEVICE_NETWORK_FILE_SYSTEM
	FileSystemNTFS    = "NTFS"
	FileSystemNetwork = "devmount"
)

type VolumeInfo struct {
	Name               string
	ReadOnly           bool
	CaseSensitive      bool
	MaxComponentLength uint32
	FileSystemName     string
	DeviceType         uint32
	Remote             bool
}

type FileInfo struct {
	Path         string
	NodeID       uint64
	ParentNodeID uint64
	Name         string
	IsDirectory  bool
	Size         int64
	Mode         uint32
	ModTime      string
}

const (
	ShareRead = 1 << iota
	ShareWrite
	ShareDelete
	ShareAll = ShareRead | ShareWrite | ShareDelete
)

type FileHandle struct {
	HandleID       uint64
	RemoteHandleID uint64
	Path           string
	Info           FileInfo
	DeleteOnClose  bool
	Share          uint32
}

type DirectoryHandle struct {
	HandleID       uint64
	RemoteCursorID uint64
	Path           string
	Info           FileInfo
}

type DirectoryPage struct {
	Entries    []FileInfo
	NextCookie uint64
	EOF        bool
}

type ReadResult struct {
	Data   []byte
	Offset int64
	EOF    bool
}

type WriteResult struct {
	BytesWritten int
	NewSize      int64
}

type Snapshot struct {
	CachedPaths      []string
	OpenFileHandles  []FileHandle
	OpenDirHandles   []DirectoryHandle
	Writeback        []WritebackSnapshot
	RootNodeID       uint64
	ReadDirBatchSize uint32
	VolumeName       string
	GitSmallFiles    int
	Watch            WatchHealth
}

type Mount struct {
	client    ProtocolClient
	opts      Options
	writeback *writebackStore

	mu               sync.RWMutex
	cacheGeneration  uint64
	pathCache        map[string]cachedPath
	cacheKeys        []string
	cacheNext        int
	evictedExpiry    time.Time
	fileHandles      map[uint64]FileHandle
	directoryHandles map[uint64]openDirectory
	nextLocalHandle  uint64
	smallFiles       map[string]cachedSmallFile
	notifyFn         func(path string, action uint32)
	watchHealth      *watchHealthState
}

func New(client ProtocolClient, opts Options) *Mount {
	if opts.RootNodeID == 0 {
		opts.RootNodeID = 1
	}
	if opts.VolumeName == "" {
		opts.VolumeName = "devmount"
	}
	if opts.ReadDirBatchSize == 0 {
		opts.ReadDirBatchSize = 128
	}
	if opts.PathCacheTTL <= 0 {
		opts.PathCacheTTL = 2 * time.Second
	}
	m := &Mount{
		client: client,
		opts:   opts,
		pathCache: map[string]cachedPath{
			"/": {
				path:      "/",
				entry:     protocol.NodeInfo{NodeID: opts.RootNodeID, ParentNodeID: opts.RootNodeID, Name: "", FileType: protocol.FileTypeDirectory},
				expiresAt: time.Now().Add(opts.PathCacheTTL),
			},
		},
		fileHandles:      map[uint64]FileHandle{},
		directoryHandles: map[uint64]openDirectory{},
		nextLocalHandle:  1,
		smallFiles:       map[string]cachedSmallFile{},
		notifyFn:         opts.OnNotify,
		watchHealth:      &watchHealthState{},
	}
	if opts.WritebackDir != "" && !opts.ReadOnly {
		store, err := newWritebackStore(opts.WritebackDir, client, opts.CaseSensitive, opts.WritebackLog, opts.WritebackBytesPerSecond)
		if err != nil {
			log.Printf("writeback: disabled (%v)", err)
		} else {
			m.writeback = store
			m.KickWriteback()
		}
	}
	return m
}

func (m *Mount) VolumeInfo() VolumeInfo {
	info := VolumeInfo{
		Name:               m.opts.VolumeName,
		ReadOnly:           m.opts.ReadOnly,
		CaseSensitive:      m.opts.CaseSensitive,
		MaxComponentLength: 255,
		FileSystemName:     FileSystemNTFS,
		DeviceType:         DeviceTypeDisk,
	}
	if m.opts.NetworkVolume {
		info.FileSystemName = FileSystemNetwork
		info.DeviceType = DeviceTypeNetwork
		info.Remote = true
	}
	return info
}

func (m *Mount) Lookup(path string) (FileInfo, error) {
	info, err := m.resolvePath(path, false)
	if err != nil {
		if m.writeback != nil {
			if local, ok := m.writeback.localInfo(path); ok {
				return local, nil
			}
		}
		return FileInfo{}, err
	}
	return m.overlayFileInfo(info), nil
}

func (m *Mount) GetAttr(path string) (FileInfo, error) {
	refresh := true
	normalized, normErr := platformwindows.NormalizeMountPath(path)
	if normErr == nil && isGitHotPath(normalized) {
		refresh = false
	}
	info, err := m.resolvePath(path, refresh)
	if err != nil {
		if m.writeback != nil {
			if local, ok := m.writeback.localInfo(path); ok {
				return local, nil
			}
		}
		return FileInfo{}, err
	}
	return m.overlayFileInfo(info), nil
}

func (m *Mount) Open(path string) (FileHandle, error) {
	info, err := m.Lookup(path)
	if err != nil {
		return FileHandle{}, err
	}
	if info.IsDirectory {
		return FileHandle{}, ErrIsDirectory
	}
	if m.writeback != nil {
		_ = m.pinLocalCopy(info)
	}
	resp, err := m.client.OpenRead(info.NodeID)
	if err != nil {
		if m.writeback == nil || !m.writeback.has(info.Path) {
			return FileHandle{}, err
		}
		info = m.overlayFileInfo(info)
		m.mu.Lock()
		defer m.mu.Unlock()
		id := m.allocLocalHandleLocked()
		h := FileHandle{HandleID: id, Path: info.Path, Info: info, Share: ShareAll}
		m.fileHandles[id] = h
		return h, nil
	}
	info.Size = resp.Size
	info = m.overlayFileInfo(info)
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.allocLocalHandleLocked()
	h := FileHandle{HandleID: id, RemoteHandleID: resp.HandleID, Path: info.Path, Info: info, Share: ShareAll}
	m.fileHandles[id] = h
	return h, nil
}

func (m *Mount) OpenWrite(path string, truncate bool) (FileHandle, error) {
	if m.opts.ReadOnly {
		return FileHandle{}, ErrReadOnly
	}
	client, err := m.writableClient()
	if err != nil {
		return FileHandle{}, err
	}
	info, err := m.Lookup(path)
	if err != nil {
		return FileHandle{}, err
	}
	if info.IsDirectory {
		return FileHandle{}, ErrIsDirectory
	}
	remoteTruncate := truncate
	if m.writeback != nil {
		info = m.pinWritebackBaseline(info)
		remoteTruncate = false
	}
	resp, err := client.OpenWrite(info.NodeID, remoteTruncate)
	if err != nil {
		if m.writeback == nil || !m.writeback.has(info.Path) {
			return FileHandle{}, err
		}
		if prepErr := m.prepareWriteback(info, truncate); prepErr != nil {
			return FileHandle{}, prepErr
		}
		info = m.overlayFileInfo(info)
		m.mu.Lock()
		defer m.mu.Unlock()
		id := m.allocLocalHandleLocked()
		h := FileHandle{HandleID: id, Path: info.Path, Info: info, Share: ShareAll}
		m.fileHandles[id] = h
		return h, nil
	}
	info.Size = resp.Size
	if err := m.prepareWriteback(info, truncate); err != nil {
		_, _ = m.client.CloseHandle(resp.HandleID)
		return FileHandle{}, err
	}
	info = m.overlayFileInfo(info)
	m.mu.Lock()
	defer m.mu.Unlock()
	if truncate && m.writeback == nil {
		m.invalidateFileLocked(info.Path)
	}
	id := m.allocLocalHandleLocked()
	h := FileHandle{HandleID: id, RemoteHandleID: resp.HandleID, Path: info.Path, Info: info, Share: ShareAll}
	m.fileHandles[id] = h
	return h, nil
}

func (m *Mount) Create(path string, overwrite bool) (FileHandle, error) {
	if m.opts.ReadOnly {
		return FileHandle{}, ErrReadOnly
	}
	client, err := m.writableClient()
	if err != nil {
		return FileHandle{}, err
	}
	normalized, err := platformwindows.NormalizeMountPath(path)
	if err != nil {
		return FileHandle{}, err
	}
	if normalized == "/" {
		return FileHandle{}, fmt.Errorf("cannot create mount root")
	}
	parentPath := gopath.Dir(normalized)
	name := gopath.Base(normalized)
	parent, err := m.Lookup(parentPath)
	if err != nil {
		return FileHandle{}, err
	}
	if !parent.IsDirectory {
		return FileHandle{}, ErrNotDirectory
	}
	resp, err := client.Create(parent.NodeID, name, overwrite)
	if err != nil {
		return FileHandle{}, wrapAlreadyExists(err)
	}
	info := fileInfoFromNode(normalized, resp.Entry)
	if err := m.prepareWriteback(info, true); err != nil {
		_, _ = m.client.CloseHandle(resp.HandleID)
		return FileHandle{}, err
	}
	info = m.overlayFileInfo(info)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cacheGeneration++
	m.cachePathLocked(normalized, resp.Entry)
	id := m.allocLocalHandleLocked()
	h := FileHandle{HandleID: id, RemoteHandleID: resp.HandleID, Path: normalized, Info: info, Share: ShareAll}
	m.fileHandles[id] = h
	return h, nil
}

func (m *Mount) OpenDirectory(path string) (DirectoryHandle, error) {
	m.mu.RLock()
	generation := m.cacheGeneration
	m.mu.RUnlock()
	info, err := m.Lookup(path)
	if err != nil {
		return DirectoryHandle{}, err
	}
	if !info.IsDirectory {
		return DirectoryHandle{}, ErrNotDirectory
	}
	expiresAt := time.Now().Add(m.opts.PathCacheTTL)
	resp, err := m.client.OpenDir(info.NodeID)
	if err != nil {
		return DirectoryHandle{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.allocLocalHandleLocked()
	h := DirectoryHandle{HandleID: id, RemoteCursorID: resp.DirCursorID, Path: info.Path, Info: info}
	m.directoryHandles[id] = openDirectory{DirectoryHandle: h, generation: generation, expiresAt: expiresAt}
	return h, nil
}

func (m *Mount) ReadDirectory(handleID uint64, cookie uint64, maxEntries uint32) (DirectoryPage, error) {
	m.mu.RLock()
	h, ok := m.directoryHandles[handleID]
	m.mu.RUnlock()
	if !ok {
		return DirectoryPage{}, ErrInvalidHandle
	}
	if maxEntries == 0 {
		maxEntries = m.opts.ReadDirBatchSize
	}
	resp, err := m.client.ReadDir(h.RemoteCursorID, cookie, maxEntries)
	if err != nil {
		return DirectoryPage{}, err
	}
	return m.directoryPage(h, resp), nil
}

func (m *Mount) Read(handleID uint64, offset int64, length uint32) (ReadResult, error) {
	m.mu.RLock()
	h, ok := m.fileHandles[handleID]
	m.mu.RUnlock()
	if !ok {
		return ReadResult{}, ErrInvalidHandle
	}
	if result, hit := m.readGitSmallFile(h.Path, offset, length); hit {
		return result, nil
	}
	if m.writeback != nil {
		if result, hit, err := m.writeback.Read(h.Path, offset, length); hit {
			return result, err
		}
	}
	if h.RemoteHandleID == 0 {
		return ReadResult{Offset: offset, EOF: true}, nil
	}
	resp, err := m.client.Read(h.RemoteHandleID, offset, length)
	if err != nil {
		return ReadResult{}, err
	}
	result := ReadResult{Data: resp.Data, Offset: resp.Offset, EOF: resp.EOF}
	if offset == 0 && result.EOF && isGitHotPath(h.Path) {
		info := h.Info
		info.Size = int64(len(result.Data))
		m.rememberGitSmallFile(h.Path, info, result.Data)
	}
	return result, nil
}

func (m *Mount) Write(handleID uint64, offset int64, data []byte) (WriteResult, error) {
	if m.opts.ReadOnly {
		return WriteResult{}, ErrReadOnly
	}
	client, err := m.writableClient()
	if err != nil {
		return WriteResult{}, err
	}
	m.mu.RLock()
	h, ok := m.fileHandles[handleID]
	m.mu.RUnlock()
	if !ok {
		return WriteResult{}, ErrInvalidHandle
	}
	if m.writeback != nil {
		written, size, err := m.writeback.Write(h.Path, offset, data)
		if err != nil {
			return WriteResult{}, err
		}
		m.updateHandleSize(handleID, size)
		return WriteResult{BytesWritten: written, NewSize: size}, nil
	}
	resp, err := client.Write(h.RemoteHandleID, offset, data)
	if err != nil {
		return WriteResult{}, err
	}
	m.mu.Lock()
	if current, ok := m.fileHandles[handleID]; ok && current.RemoteHandleID == h.RemoteHandleID {
		current.Info.Size = resp.NewSize
		m.fileHandles[handleID] = current
		m.invalidateFileLocked(current.Path)
	}
	m.mu.Unlock()
	return WriteResult{BytesWritten: resp.BytesWritten, NewSize: resp.NewSize}, nil
}

func (m *Mount) Flush(handleID uint64) error {
	if m.opts.ReadOnly {
		return ErrReadOnly
	}
	client, err := m.writableClient()
	if err != nil {
		return err
	}
	m.mu.RLock()
	h, ok := m.fileHandles[handleID]
	m.mu.RUnlock()
	if !ok {
		return ErrInvalidHandle
	}
	if m.writeback != nil {
		if err := m.writeback.Flush(h.Path); err != nil {
			return err
		}
		m.publishFlushedInfo(handleID, h.Path)
		return nil
	}
	if _, err = client.Flush(h.RemoteHandleID); err != nil {
		return err
	}
	m.publishFlushedInfo(handleID, h.Path)
	return nil
}

func (m *Mount) publishFlushedInfo(handleID uint64, path string) {
	info, err := m.GetAttr(path)
	if err != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if current, ok := m.fileHandles[handleID]; ok {
		current.Info.Size = info.Size
		current.Info.ModTime = info.ModTime
		m.fileHandles[handleID] = current
	}
	key := m.cacheKey(path)
	if cached, ok := m.pathCache[key]; ok {
		cached.entry.Size = info.Size
		cached.entry.ModTime = info.ModTime
		cached.expiresAt = time.Now().Add(m.opts.PathCacheTTL)
		m.pathCache[key] = cached
		return
	}
	if info.NodeID == 0 {
		return
	}
	fileType := protocol.FileTypeFile
	if info.IsDirectory {
		fileType = protocol.FileTypeDirectory
	}
	m.cachePathLocked(path, protocol.NodeInfo{
		NodeID: info.NodeID, ParentNodeID: info.ParentNodeID, Name: info.Name,
		FileType: fileType, Size: info.Size, Mode: info.Mode, ModTime: info.ModTime,
	})
}

func (m *Mount) Truncate(handleID uint64, size int64) (int64, error) {
	if m.opts.ReadOnly {
		return 0, ErrReadOnly
	}
	if size < 0 {
		return 0, fmt.Errorf("invalid truncate size")
	}
	client, err := m.writableClient()
	if err != nil {
		return 0, err
	}
	m.mu.RLock()
	h, ok := m.fileHandles[handleID]
	m.mu.RUnlock()
	if !ok {
		return 0, ErrInvalidHandle
	}
	if m.writeback != nil {
		newSize, err := m.writeback.Truncate(h.Path, size)
		if err != nil {
			return 0, err
		}
		m.updateHandleSize(handleID, newSize)
		return newSize, nil
	}
	resp, err := client.Truncate(h.RemoteHandleID, size)
	if err != nil {
		return 0, err
	}
	m.mu.Lock()
	if current, ok := m.fileHandles[handleID]; ok && current.RemoteHandleID == h.RemoteHandleID {
		current.Info.Size = resp.Size
		m.fileHandles[handleID] = current
		m.invalidateFileLocked(current.Path)
	}
	m.mu.Unlock()
	return resp.Size, nil
}

func (m *Mount) SetDeleteOnClose(handleID uint64, enabled bool) error {
	if m.opts.ReadOnly {
		return ErrReadOnly
	}
	client, err := m.writableClient()
	if err != nil {
		return err
	}
	m.mu.RLock()
	h, ok := m.fileHandles[handleID]
	m.mu.RUnlock()
	if !ok {
		return ErrInvalidHandle
	}
	if _, err = client.SetDeleteOnClose(h.RemoteHandleID, enabled); err != nil {
		return err
	}
	m.mu.Lock()
	if current, ok := m.fileHandles[handleID]; ok && current.RemoteHandleID == h.RemoteHandleID {
		current.DeleteOnClose = enabled
		m.fileHandles[handleID] = current
	}
	m.mu.Unlock()
	return nil
}

func (m *Mount) Rename(srcPath, dstPath string, replace bool) (FileInfo, error) {
	if m.opts.ReadOnly {
		return FileInfo{}, ErrReadOnly
	}
	client, err := m.writableClient()
	if err != nil {
		return FileInfo{}, err
	}
	src, err := platformwindows.NormalizeMountPath(srcPath)
	if err != nil {
		return FileInfo{}, err
	}
	dst, err := platformwindows.NormalizeMountPath(dstPath)
	if err != nil {
		return FileInfo{}, err
	}
	if src == "/" || dst == "/" {
		return FileInfo{}, fmt.Errorf("cannot rename mount root")
	}
	srcParent, err := m.Lookup(gopath.Dir(src))
	if err != nil {
		return FileInfo{}, err
	}
	dstParent, err := m.Lookup(gopath.Dir(dst))
	if err != nil {
		return FileInfo{}, err
	}
	resp, err := client.Rename(srcParent.NodeID, gopath.Base(src), dstParent.NodeID, gopath.Base(dst), replace)
	if err != nil {
		return FileInfo{}, err
	}
	m.mu.Lock()
	m.invalidatePathsLocked(map[string]struct{}{m.cacheKey(src): {}, m.cacheKey(dst): {}})
	m.cachePathLocked(dst, resp.Entry)
	for id, handle := range m.fileHandles {
		suffix, ok := mountPathSuffix(handle.Path, src, m.opts.CaseSensitive)
		if !ok {
			continue
		}
		handle.Path = dst + suffix
		handle.Info.Path = handle.Path
		if handle.Path == dst {
			handle.Info.ParentNodeID = resp.Entry.ParentNodeID
			handle.Info.Name = resp.Entry.Name
		}
		m.fileHandles[id] = handle
	}
	for id, handle := range m.directoryHandles {
		suffix, ok := mountPathSuffix(handle.Path, src, m.opts.CaseSensitive)
		if !ok {
			continue
		}
		handle.Path = dst + suffix
		handle.Info.Path = handle.Path
		if handle.Path == dst {
			handle.Info.ParentNodeID = resp.Entry.ParentNodeID
			handle.Info.Name = resp.Entry.Name
		}
		m.directoryHandles[id] = handle
	}
	m.mu.Unlock()
	if m.writeback != nil {
		m.writeback.Rename(src, dst)
	}
	return fileInfoFromNode(dst, resp.Entry), nil
}

func (m *Mount) CreateDirectory(path string) (FileInfo, error) {
	if m.opts.ReadOnly {
		return FileInfo{}, ErrReadOnly
	}
	client, err := m.writableClient()
	if err != nil {
		return FileInfo{}, err
	}
	normalized, err := platformwindows.NormalizeMountPath(path)
	if err != nil {
		return FileInfo{}, err
	}
	if normalized == "/" {
		return FileInfo{}, fmt.Errorf("cannot create mount root")
	}
	parentPath := gopath.Dir(normalized)
	parent, err := m.Lookup(parentPath)
	if err != nil {
		return FileInfo{}, err
	}
	if !parent.IsDirectory {
		return FileInfo{}, ErrNotDirectory
	}
	resp, err := client.CreateDirectory(parent.NodeID, gopath.Base(normalized))
	if err != nil {
		return FileInfo{}, wrapAlreadyExists(err)
	}
	m.mu.Lock()
	m.cacheGeneration++
	m.cachePathLocked(normalized, resp.Entry)
	m.mu.Unlock()
	return fileInfoFromNode(normalized, resp.Entry), nil
}

func (m *Mount) RemoveDirectory(path string) error {
	if m.opts.ReadOnly {
		return ErrReadOnly
	}
	client, err := m.writableClient()
	if err != nil {
		return err
	}
	normalized, err := platformwindows.NormalizeMountPath(path)
	if err != nil {
		return err
	}
	if normalized == "/" {
		return fmt.Errorf("cannot remove mount root")
	}
	parentPath := gopath.Dir(normalized)
	parent, err := m.Lookup(parentPath)
	if err != nil {
		return err
	}
	resp, err := client.RemoveDirectory(parent.NodeID, gopath.Base(normalized))
	if err != nil {
		return err
	}
	if !resp.Removed {
		return fmt.Errorf("remote directory was not removed")
	}
	m.mu.Lock()
	m.invalidatePathsLocked(map[string]struct{}{m.cacheKey(normalized): {}})
	m.mu.Unlock()
	return nil
}

func (m *Mount) Close(handleID uint64) error {
	m.mu.RLock()
	if h, ok := m.fileHandles[handleID]; ok {
		m.mu.RUnlock()
		if m.writeback != nil {
			if h.DeleteOnClose {
				m.writeback.Discard(h.Path)
			} else {
				_ = m.writeback.Complete(h.Path)
			}
		}
		var err error
		if h.RemoteHandleID != 0 {
			_, err = m.client.CloseHandle(h.RemoteHandleID)
		}
		if err == nil || m.writeback != nil {
			m.mu.Lock()
			if current, ok := m.fileHandles[handleID]; ok && current.DeleteOnClose {
				m.invalidateFileLocked(current.Path)
			}
			delete(m.fileHandles, handleID)
			m.mu.Unlock()
			return nil
		}
		return err
	}
	if h, ok := m.directoryHandles[handleID]; ok {
		m.mu.RUnlock()
		_, err := m.client.CloseDir(h.RemoteCursorID)
		if err == nil {
			m.mu.Lock()
			delete(m.directoryHandles, handleID)
			m.mu.Unlock()
		}
		return err
	}
	m.mu.RUnlock()
	return ErrInvalidHandle
}

func (m *Mount) GetHandleInfo(handleID uint64) (FileInfo, error) {
	m.mu.RLock()
	if handle, ok := m.fileHandles[handleID]; ok {
		info := handle.Info
		m.mu.RUnlock()
		return m.overlayFileInfo(info), nil
	}
	if handle, ok := m.directoryHandles[handleID]; ok {
		info := handle.Info
		m.mu.RUnlock()
		return info, nil
	}
	m.mu.RUnlock()
	return FileInfo{}, ErrInvalidHandle
}

func (m *Mount) Snapshot() Snapshot {
	m.mu.Lock()
	now := time.Now()
	cachedPaths := make([]string, 0, len(m.pathCache))
	for key, cached := range m.pathCache {
		if cached.expired(now) {
			m.removeCachedPathLocked(key, cached)
			continue
		}
		cachedPaths = append(cachedPaths, cached.path)
	}
	fileHandles := make([]FileHandle, 0, len(m.fileHandles))
	for _, h := range m.fileHandles {
		fileHandles = append(fileHandles, h)
	}
	dirHandles := make([]DirectoryHandle, 0, len(m.directoryHandles))
	for _, h := range m.directoryHandles {
		dirHandles = append(dirHandles, h.DirectoryHandle)
	}
	m.mu.Unlock()
	sort.Strings(cachedPaths)
	var writeback []WritebackSnapshot
	if m.writeback != nil {
		writeback = m.writeback.snapshot()
	}
	gitFiles := 0
	if m.smallFiles != nil {
		gitFiles = len(m.smallFiles)
	}
	return Snapshot{
		CachedPaths:      cachedPaths,
		OpenFileHandles:  fileHandles,
		OpenDirHandles:   dirHandles,
		Writeback:        writeback,
		RootNodeID:       m.opts.RootNodeID,
		ReadDirBatchSize: m.opts.ReadDirBatchSize,
		VolumeName:       m.opts.VolumeName,
		GitSmallFiles:    gitFiles,
		Watch:            m.WatchHealth(),
	}
}

func (m *Mount) ApplyRecovery(report clientcore.RecoveryReport) {
	if report.Recreated {
		m.mu.Lock()
		clear(m.fileHandles)
		clear(m.directoryHandles)
		m.invalidateAllLocked()
		m.mu.Unlock()
		m.KickWriteback()
		return
	}
	nodes := make(map[uint64]*protocol.RevalidateEntry, len(report.Nodes))
	for i := range report.Nodes {
		nodes[report.Nodes[i].NodeID] = &report.Nodes[i]
	}
	recovered := make(map[uint64]protocol.RecoverHandleResult, len(report.Handles))
	for _, result := range report.Handles {
		recovered[result.PreviousHandleID] = result
	}
	m.mu.Lock()
	for localID, handle := range m.fileHandles {
		result, ok := recovered[handle.RemoteHandleID]
		if !ok {
			continue
		}
		if result.Error != "" || result.HandleID == 0 {
			delete(m.fileHandles, localID)
			continue
		}
		handle.RemoteHandleID = result.HandleID
		handle.Info.Size = result.Size
		handle.DeleteOnClose = handle.DeleteOnClose || result.DeleteOnClose
		m.fileHandles[localID] = handle
	}
	m.revalidatePathsLocked(nodes)
	recoveredCursors := make(map[uint64]protocol.RecoverDirCursorResult, len(report.DirCursors))
	for _, result := range report.DirCursors {
		recoveredCursors[result.PreviousDirCursorID] = result
	}
	for localID, handle := range m.directoryHandles {
		result, ok := recoveredCursors[handle.RemoteCursorID]
		if !ok {
			continue
		}
		if result.Error != "" || result.DirCursorID == 0 {
			delete(m.directoryHandles, localID)
			continue
		}
		handle.RemoteCursorID = result.DirCursorID
		handle.resume = nil
		m.directoryHandles[localID] = handle
	}
	m.mu.Unlock()
	m.KickWriteback()
}

func (m *Mount) InvalidateEvents(events []protocol.WatchEvent) {
	paths := make(map[string]struct{}, len(events))
	for _, event := range events {
		for _, rawPath := range [...]string{event.Path, event.OldPath} {
			if rawPath == "" {
				continue
			}
			path, err := platformwindows.NormalizeMountPath(rawPath)
			if err != nil {
				continue
			}
			paths[m.cacheKey(path)] = struct{}{}
		}
	}
	if len(paths) != 0 {
		m.mu.Lock()
		m.invalidatePathsLocked(paths)
		m.dropGitSmallFilesLocked(paths)
		m.mu.Unlock()
	}
	m.notifyEvents(events)
	m.RecordWatchEvents(len(events), 0, 0)
}

func (m *Mount) InvalidateAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.invalidateAllLocked()
}

func (m *Mount) invalidateAllLocked() {
	m.cacheGeneration++
	m.cacheKeys = nil
	m.cacheNext = 0
	m.evictedExpiry = time.Time{}
	m.pathCache = map[string]cachedPath{
		m.cacheKey("/"): {
			path:      "/",
			entry:     protocol.NodeInfo{NodeID: m.opts.RootNodeID, ParentNodeID: m.opts.RootNodeID, Name: "", FileType: protocol.FileTypeDirectory},
			expiresAt: time.Now().Add(m.opts.PathCacheTTL),
		},
	}
	m.smallFiles = map[string]cachedSmallFile{}
}

func (m *Mount) invalidateFileLocked(path string) {
	m.cacheGeneration++
	key := m.cacheKey(path)
	if cached, ok := m.pathCache[key]; ok && key != "/" {
		m.removeCachedPathLocked(key, cached)
	}
}

// Check each cached path once per batch, even when a rename reports both
// names multiple times. An ancestor need not have a cache entry of its own.
func (m *Mount) invalidatePathsLocked(paths map[string]struct{}) {
	if _, root := paths["/"]; root {
		m.invalidateAllLocked()
		return
	}
	m.cacheGeneration++
	now := time.Now()
	for key, cached := range m.pathCache {
		if cached.expired(now) {
			m.removeCachedPathLocked(key, cached)
			continue
		}
		for path := key; path != ""; path = path[:strings.LastIndexByte(path, '/')] {
			if _, match := paths[path]; match {
				m.removeCachedPathLocked(key, cached)
				break
			}
		}
	}
}

func (m *Mount) resolvePath(input string, refresh bool) (FileInfo, error) {
	normalized, err := platformwindows.NormalizeMountPath(input)
	if err != nil {
		return FileInfo{}, err
	}
	key := m.cacheKey(normalized)
	m.mu.RLock()
	generation := m.cacheGeneration
	cached, found := m.pathCache[key]
	hit := found && time.Now().Before(cached.expiresAt)
	m.mu.RUnlock()
	current := protocol.NodeInfo{NodeID: m.opts.RootNodeID, ParentNodeID: m.opts.RootNodeID, FileType: protocol.FileTypeDirectory}
	if hit || normalized == "/" {
		if hit {
			current = cached.entry
		}
		if refresh {
			resp, err := m.client.GetAttr(current.NodeID)
			if err != nil {
				info := fileInfoFromNode(normalized, current)
				if m.writeback != nil && m.writeback.has(normalized) {
					return m.overlayFileInfo(info), nil
				}
				return FileInfo{}, err
			}
			current = resp.Entry
			m.cacheIfCurrent(generation, normalized, current)
		}
		return fileInfoFromNode(normalized, current), nil
	}
	if found {
		m.mu.Lock()
		if expired, ok := m.pathCache[key]; ok && !time.Now().Before(expired.expiresAt) {
			m.removeCachedPathLocked(key, expired)
		}
		m.mu.Unlock()
	}

	// Lookup returns the same full NodeInfo as GetAttr. Only a lookup of
	// the final component in this call can satisfy an explicit refresh.
	end := 0
	for part := range strings.SplitSeq(normalized[1:], "/") {
		end += len(part) + 1
		nextPath := normalized[:end]
		if end != len(normalized) {
			m.mu.RLock()
			parent, ok := m.pathCache[m.cacheKey(nextPath)]
			m.mu.RUnlock()
			if ok && time.Now().Before(parent.expiresAt) {
				current = parent.entry
				continue
			}
		}
		resp, err := m.client.Lookup(current.NodeID, part)
		if err != nil {
			return FileInfo{}, fmt.Errorf("lookup %s: %w", nextPath, err)
		}
		current = resp.Entry
		m.cacheIfCurrent(generation, nextPath, current)
	}
	return fileInfoFromNode(normalized, current), nil
}

func (m *Mount) cacheIfCurrent(generation uint64, path string, entry protocol.NodeInfo) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if generation == m.cacheGeneration {
		m.cachePathLocked(path, entry)
	}
}

func (m *Mount) cacheKey(path string) string {
	if m.opts.CaseSensitive {
		return path
	}
	return strings.ToLower(path)
}

func (m *Mount) writableClient() (WritableProtocolClient, error) {
	client, ok := m.client.(WritableProtocolClient)
	if !ok {
		return nil, ErrUnsupported
	}
	return client, nil
}

func wrapAlreadyExists(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrAlreadyExists) {
		return err
	}
	var protocolErr *clientcore.ProtocolError
	if errors.As(err, &protocolErr) && protocolErr.Code == protocol.ErrAlreadyExists {
		return fmt.Errorf("%w: %v", ErrAlreadyExists, err)
	}
	msg := err.Error()
	if strings.Contains(msg, string(protocol.ErrAlreadyExists)) || strings.Contains(msg, "already exists") {
		return fmt.Errorf("%w: %v", ErrAlreadyExists, err)
	}
	return err
}

func (m *Mount) pinLocalCopy(info FileInfo) error {
	if m.writeback == nil || info.IsDirectory {
		return nil
	}
	if m.writeback.has(info.Path) {
		return nil
	}
	data, err := m.readRemoteFile(info.NodeID)
	if err != nil {
		return err
	}
	info.Size = int64(len(data))
	return m.writeback.pin(info, data)
}

func (m *Mount) allocLocalHandleLocked() uint64 {
	id := m.nextLocalHandle
	m.nextLocalHandle++
	return id
}

func mountPathSuffix(path, root string, caseSensitive bool) (string, bool) {
	equal := func(left, right string) bool {
		if caseSensitive {
			return left == right
		}
		return strings.EqualFold(left, right)
	}
	if equal(path, root) {
		return "", true
	}
	prefix := strings.TrimSuffix(root, "/") + "/"
	if len(path) < len(prefix) || !equal(path[:len(prefix)], prefix) {
		return "", false
	}
	return path[len(root):], true
}

func fileInfoFromNode(path string, node protocol.NodeInfo) FileInfo {
	name := node.Name
	if name == "" && path != "/" {
		parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
		name = parts[len(parts)-1]
	}
	return FileInfo{Path: path, NodeID: node.NodeID, ParentNodeID: node.ParentNodeID, Name: name, IsDirectory: node.FileType == protocol.FileTypeDirectory, Size: node.Size, Mode: node.Mode, ModTime: node.ModTime}
}
