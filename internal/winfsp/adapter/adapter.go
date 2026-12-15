package adapter

import "developer-mount/internal/mountcore"

type Adapter struct{ mount *mountcore.Mount }
type OpenResult struct {
	HandleID uint64
	Info     mountcore.FileInfo
}
type VolumeInfo = mountcore.VolumeInfo
type DirectoryPage = mountcore.DirectoryPage
type ReadResult = mountcore.ReadResult
type WriteResult = mountcore.WriteResult

func New(mount *mountcore.Mount) *Adapter                              { return &Adapter{mount: mount} }
func (a *Adapter) GetVolumeInfo() VolumeInfo                           { return a.mount.VolumeInfo() }
func (a *Adapter) GetFileInfo(path string) (mountcore.FileInfo, error) { return a.mount.GetAttr(path) }
func (a *Adapter) GetHandleInfo(handleID uint64) (mountcore.FileInfo, error) {
	return a.mount.GetHandleInfo(handleID)
}
func (a *Adapter) Open(path string) (OpenResult, error) {
	h, err := a.mount.Open(path)
	if err != nil {
		return OpenResult{}, err
	}
	return OpenResult{HandleID: h.HandleID, Info: h.Info}, nil
}
func (a *Adapter) OpenWrite(path string, truncate bool) (OpenResult, error) {
	h, err := a.mount.OpenWrite(path, truncate)
	if err != nil {
		return OpenResult{}, err
	}
	return OpenResult{HandleID: h.HandleID, Info: h.Info}, nil
}
func (a *Adapter) Create(path string, overwrite bool) (OpenResult, error) {
	h, err := a.mount.Create(path, overwrite)
	if err != nil {
		return OpenResult{}, err
	}
	return OpenResult{HandleID: h.HandleID, Info: h.Info}, nil
}
func (a *Adapter) OpenDirectory(path string) (OpenResult, error) {
	h, err := a.mount.OpenDirectory(path)
	if err != nil {
		return OpenResult{}, err
	}
	return OpenResult{HandleID: h.HandleID, Info: h.Info}, nil
}
func (a *Adapter) ReadDirectory(handleID uint64, cookie uint64, maxEntries uint32) (DirectoryPage, error) {
	return a.mount.ReadDirectory(handleID, cookie, maxEntries)
}
func (a *Adapter) ReadDirectoryAfter(handleID uint64, marker string, emit func(mountcore.FileInfo) bool) (bool, error) {
	return a.mount.ReadDirectoryAfter(handleID, marker, emit)
}
func (a *Adapter) ReadDirectoryFrom(handleID, cookie uint64, emit func(mountcore.FileInfo, uint64) bool) (bool, error) {
	return a.mount.ReadDirectoryFrom(handleID, cookie, emit)
}
func (a *Adapter) Read(handleID uint64, offset int64, length uint32) (ReadResult, error) {
	return a.mount.Read(handleID, offset, length)
}
func (a *Adapter) Write(handleID uint64, offset int64, data []byte) (WriteResult, error) {
	return a.mount.Write(handleID, offset, data)
}
func (a *Adapter) Flush(handleID uint64) error {
	return a.mount.Flush(handleID)
}
func (a *Adapter) Truncate(handleID uint64, size int64) (int64, error) {
	return a.mount.Truncate(handleID, size)
}
func (a *Adapter) SetDeleteOnClose(handleID uint64, enabled bool) error {
	return a.mount.SetDeleteOnClose(handleID, enabled)
}
func (a *Adapter) Rename(srcPath, dstPath string, replace bool) (mountcore.FileInfo, error) {
	return a.mount.Rename(srcPath, dstPath, replace)
}
func (a *Adapter) CreateDirectory(path string) (mountcore.FileInfo, error) {
	return a.mount.CreateDirectory(path)
}
func (a *Adapter) RemoveDirectory(path string) error { return a.mount.RemoveDirectory(path) }
func (a *Adapter) Close(handleID uint64) error       { return a.mount.Close(handleID) }
func (a *Adapter) Snapshot() mountcore.Snapshot      { return a.mount.Snapshot() }
