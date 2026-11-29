package winfsp

import (
	"fmt"
	"sync"

	"developer-mount/internal/mountcore"
	adapterpkg "developer-mount/internal/winfsp/adapter"
)

type FileInfo = mountcore.FileInfo
type DirectoryPage = mountcore.DirectoryPage
type VolumeInfo = mountcore.VolumeInfo

type OpenResult struct {
	HandleID uint64
	Info     FileInfo
}

type SecurityInfo struct {
	Path          string   `json:"path"`
	Descriptor    string   `json:"descriptor"`
	Owner         string   `json:"owner"`
	Group         string   `json:"group"`
	Access        []string `json:"access,omitempty"`
	ReadOnly      bool     `json:"read_only"`
	HandleBound   bool     `json:"handle_bound"`
	Directory     bool     `json:"directory"`
	DeleteOnClose bool     `json:"delete_on_close,omitempty"`
	CleanupState  string   `json:"cleanup_state,omitempty"`
	FlushState    string   `json:"flush_state,omitempty"`
	Source        string   `json:"source,omitempty"`
	Summary       string   `json:"summary,omitempty"`
}

type handleState struct {
	Info          FileInfo
	DeleteOnClose bool
	Cleaned       bool
	Flushed       bool
}

type Callbacks struct {
	adapter *adapterpkg.Adapter
	mu      sync.Mutex
	handles map[uint64]handleState
}

func NewCallbacks(a *adapterpkg.Adapter) *Callbacks {
	return &Callbacks{adapter: a, handles: map[uint64]handleState{}}
}
func (c *Callbacks) GetVolumeInfo() (VolumeInfo, NTStatus) {
	return c.adapter.GetVolumeInfo(), StatusSuccess
}
func (c *Callbacks) GetFileInfo(path string) (FileInfo, NTStatus) {
	info, err := c.adapter.GetFileInfo(path)
	if err != nil {
		status := mapError(err)
		nativeTraceError("callbacks.get_file_info", "adapter GetFileInfo failed", map[string]string{"path": path, "error": err.Error(), "ntstatus": StatusName(status)})
		return FileInfo{}, status
	}
	return info, StatusSuccess
}
func (c *Callbacks) Create(path string, isDirectory bool) NTStatus {
	if path == "" {
		return StatusObjectPathNotFound
	}
	return StatusAccessDenied
}
func (c *Callbacks) Open(path string) (OpenResult, NTStatus) {
	result, err := c.adapter.Open(path)
	if err != nil {
		status := mapError(err)
		nativeTraceError("callbacks.open", "adapter Open failed", map[string]string{"path": path, "error": err.Error(), "ntstatus": StatusName(status)})
		return OpenResult{}, status
	}
	c.trackHandle(result.HandleID, result.Info)
	return OpenResult{HandleID: result.HandleID, Info: result.Info}, StatusSuccess
}
func (c *Callbacks) OpenDirectory(path string) (OpenResult, NTStatus) {
	result, err := c.adapter.OpenDirectory(path)
	if err != nil {
		status := mapError(err)
		nativeTraceError("callbacks.open_directory", "adapter OpenDirectory failed", map[string]string{"path": path, "error": err.Error(), "ntstatus": StatusName(status)})
		return OpenResult{}, status
	}
	c.trackHandle(result.HandleID, result.Info)
	return OpenResult{HandleID: result.HandleID, Info: result.Info}, StatusSuccess
}
func (c *Callbacks) Overwrite(handleID uint64, allocationSize uint64, fileAttributes uint32, replaceFileAttributes bool) NTStatus {
	if _, ok := c.lookupHandle(handleID); !ok {
		return StatusInvalidHandle
	}
	return StatusAccessDenied
}
func (c *Callbacks) ReadDirectory(handleID uint64, cookie uint64, maxEntries uint32) (DirectoryPage, NTStatus) {
	page, err := c.adapter.ReadDirectory(handleID, cookie, maxEntries)
	if err != nil {
		status := mapError(err)
		nativeTraceError("callbacks.read_directory", "adapter ReadDirectory failed", map[string]string{"handle_id": fmt.Sprintf("%d", handleID), "cookie": fmt.Sprintf("%d", cookie), "error": err.Error(), "ntstatus": StatusName(status)})
		return DirectoryPage{}, status
	}
	return page, StatusSuccess
}
func (c *Callbacks) Read(handleID uint64, offset int64, length uint32) ([]byte, bool, NTStatus) {
	result, err := c.adapter.Read(handleID, offset, length)
	if err != nil {
		status := mapError(err)
		nativeTraceError("callbacks.read", "adapter Read failed", map[string]string{"handle_id": fmt.Sprintf("%d", handleID), "offset": fmt.Sprintf("%d", offset), "length": fmt.Sprintf("%d", length), "error": err.Error(), "ntstatus": StatusName(status)})
		return nil, false, status
	}
	return result.Data, result.EOF, StatusSuccess
}
func (c *Callbacks) Write(handleID uint64, offset int64, data []byte, constrainedIo bool) (uint32, NTStatus) {
	if _, ok := c.lookupHandle(handleID); !ok {
		return 0, StatusInvalidHandle
	}
	return 0, StatusAccessDenied
}
func (c *Callbacks) Cleanup(handleID uint64) NTStatus {
	state, ok := c.lookupHandle(handleID)
	if !ok {
		return StatusInvalidHandle
	}
	state.Cleaned = true
	c.updateHandle(handleID, state)
	return StatusSuccess
}
func (c *Callbacks) Flush(handleID uint64) NTStatus {
	state, ok := c.lookupHandle(handleID)
	if !ok {
		return StatusInvalidHandle
	}
	state.Flushed = true
	c.updateHandle(handleID, state)
	return StatusSuccess
}
func (c *Callbacks) GetFileInfoByHandle(handleID uint64) (FileInfo, NTStatus) {
	state, ok := c.lookupHandle(handleID)
	if !ok {
		return FileInfo{}, StatusInvalidHandle
	}
	return state.Info, StatusSuccess
}
func (c *Callbacks) SetBasicInfo(handleID uint64, fileAttributes uint32) NTStatus {
	if _, ok := c.lookupHandle(handleID); !ok {
		return StatusInvalidHandle
	}
	return StatusAccessDenied
}
func (c *Callbacks) SetFileSize(handleID uint64, newSize int64, setAllocationSize bool) NTStatus {
	if _, ok := c.lookupHandle(handleID); !ok {
		return StatusInvalidHandle
	}
	return StatusAccessDenied
}
func (c *Callbacks) CanDelete(path string) NTStatus {
	if _, status := c.GetFileInfo(path); status != StatusSuccess {
		return status
	}
	return StatusAccessDenied
}
func (c *Callbacks) Rename(handleID uint64, newPath string, replaceIfExists bool) NTStatus {
	if _, ok := c.lookupHandle(handleID); !ok {
		return StatusInvalidHandle
	}
	if newPath == "" {
		return StatusObjectPathNotFound
	}
	return StatusAccessDenied
}
func (c *Callbacks) GetSecurityByName(path string) (SecurityInfo, NTStatus) {
	info, status := c.GetFileInfo(path)
	if status != StatusSuccess {
		return SecurityInfo{}, status
	}
	return securityInfoFromDescriptor(DefaultNativeSecurityDescriptor(info, SecurityDescriptorOptions{Source: SecuritySourceByName})), StatusSuccess
}
func (c *Callbacks) GetSecurity(handleID uint64) (SecurityInfo, NTStatus) {
	state, ok := c.lookupHandle(handleID)
	if !ok {
		return SecurityInfo{}, StatusInvalidHandle
	}
	descriptor := DefaultNativeSecurityDescriptor(state.Info, SecurityDescriptorOptions{HandleBound: true, DeleteOnClose: state.DeleteOnClose, Cleaned: state.Cleaned, Flushed: state.Flushed, Source: SecuritySourceByHandle})
	return securityInfoFromDescriptor(descriptor), StatusSuccess
}
func (c *Callbacks) SetSecurity(handleID uint64, securityDescriptor string) NTStatus {
	if _, ok := c.lookupHandle(handleID); !ok {
		return StatusInvalidHandle
	}
	return StatusAccessDenied
}
func (c *Callbacks) SetDeleteOnClose(handleID uint64, enabled bool) NTStatus {
	state, ok := c.lookupHandle(handleID)
	if !ok {
		return StatusInvalidHandle
	}
	state.DeleteOnClose = enabled
	c.updateHandle(handleID, state)
	if enabled {
		return StatusAccessDenied
	}
	return StatusSuccess
}
func (c *Callbacks) Close(handleID uint64) NTStatus {
	if err := c.adapter.Close(handleID); err != nil {
		status := mapError(err)
		nativeTraceError("callbacks.close", "adapter Close failed", map[string]string{"handle_id": fmt.Sprintf("%d", handleID), "error": err.Error(), "ntstatus": StatusName(status)})
		return status
	}
	c.untrackHandle(handleID)
	return StatusSuccess
}
func (c *Callbacks) Snapshot() mountcore.Snapshot { return c.adapter.Snapshot() }

func (c *Callbacks) trackHandle(handleID uint64, info FileInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.handles == nil {
		c.handles = map[uint64]handleState{}
	}
	c.handles[handleID] = handleState{Info: info}
}
func (c *Callbacks) lookupHandle(handleID uint64) (handleState, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	info, ok := c.handles[handleID]
	return info, ok
}
func (c *Callbacks) updateHandle(handleID uint64, state handleState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.handles == nil {
		c.handles = map[uint64]handleState{}
	}
	c.handles[handleID] = state
}
func (c *Callbacks) untrackHandle(handleID uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.handles, handleID)
}
func securityInfoFromDescriptor(d NativeSecurityDescriptor) SecurityInfo {
	return SecurityInfo{Path: d.Path, Descriptor: d.SDDL, Owner: d.Owner, Group: d.Group, Access: d.Access, ReadOnly: d.ReadOnly, HandleBound: d.HandleBound, Directory: d.Directory, DeleteOnClose: d.DeleteOnClose, CleanupState: d.CleanupState, FlushState: d.FlushState, Source: string(d.Source), Summary: d.Summary()}
}

func (c *Callbacks) adopt(result adapterpkg.OpenResult, err error) (OpenResult, NTStatus) {
	if err != nil {
		return OpenResult{}, mapError(err)
	}
	c.trackHandle(result.HandleID, result.Info)
	return OpenResult{HandleID: result.HandleID, Info: result.Info}, StatusSuccess
}

func (c *Callbacks) GetHandleInfo(handleID uint64) (FileInfo, NTStatus) {
	info, err := c.adapter.GetHandleInfo(handleID)
	if err != nil {
		return FileInfo{}, mapError(err)
	}
	return info, StatusSuccess
}

func (c *Callbacks) OpenWrite(path string, truncate bool) (OpenResult, NTStatus) {
	return c.adopt(c.adapter.OpenWrite(path, truncate))
}

func (c *Callbacks) CreateWritable(path string, overwrite bool) (OpenResult, NTStatus) {
	return c.adopt(c.adapter.Create(path, overwrite))
}

func (c *Callbacks) WriteData(handleID uint64, offset int64, data []byte) (mountcore.WriteResult, NTStatus) {
	result, err := c.adapter.Write(handleID, offset, data)
	if err != nil {
		return mountcore.WriteResult{}, mapError(err)
	}
	return result, StatusSuccess
}

func (c *Callbacks) FlushData(handleID uint64) NTStatus {
	if err := c.adapter.Flush(handleID); err != nil {
		return mapError(err)
	}
	if state, ok := c.lookupHandle(handleID); ok {
		state.Flushed = true
		c.updateHandle(handleID, state)
	}
	return StatusSuccess
}

func (c *Callbacks) Truncate(handleID uint64, size int64) (int64, NTStatus) {
	next, err := c.adapter.Truncate(handleID, size)
	if err != nil {
		return 0, mapError(err)
	}
	return next, StatusSuccess
}

func (c *Callbacks) SetDeleteOnCloseData(handleID uint64, enabled bool) NTStatus {
	if err := c.adapter.SetDeleteOnClose(handleID, enabled); err != nil {
		return mapError(err)
	}
	if state, ok := c.lookupHandle(handleID); ok {
		state.DeleteOnClose = enabled
		c.updateHandle(handleID, state)
	}
	return StatusSuccess
}

func (c *Callbacks) RenamePaths(srcPath, dstPath string, replace bool) (FileInfo, NTStatus) {
	info, err := c.adapter.Rename(srcPath, dstPath, replace)
	if err != nil {
		return FileInfo{}, mapError(err)
	}
	return info, StatusSuccess
}

func (c *Callbacks) CreateDirectory(path string) (FileInfo, NTStatus) {
	info, err := c.adapter.CreateDirectory(path)
	if err != nil {
		return FileInfo{}, mapError(err)
	}
	return info, StatusSuccess
}

func (c *Callbacks) RemoveDirectory(path string) NTStatus {
	if err := c.adapter.RemoveDirectory(path); err != nil {
		return mapError(err)
	}
	return StatusSuccess
}
