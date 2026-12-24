//go:build windows

package winfsp

import (
	"syscall"
	"testing"
	"unsafe"

	"developer-mount/internal/mountcore"
	adapterpkg "developer-mount/internal/winfsp/adapter"
)

func TestDefaultVolumeParamsDisablesFileInfoTimeout(t *testing.T) {
	mount := mountcore.New(nil, mountcore.Options{RootNodeID: 1})
	callbacks := NewCallbacks(adapterpkg.New(mount))
	params := defaultVolumeParams(HostConfig{MountPoint: "V:"}, callbacks)
	timeout := uint32(params[32]) | uint32(params[33])<<8 | uint32(params[34])<<16 | uint32(params[35])<<24
	if timeout != 0 {
		t.Fatalf("FileInfoTimeout = %d, want 0", timeout)
	}
	flags := uint32(params[36]) | uint32(params[37])<<8 | uint32(params[38])<<16 | uint32(params[39])<<24
	if flags&(1<<14) == 0 {
		t.Fatalf("FlushAndPurgeOnCleanup missing from volume flags 0x%x", flags)
	}
}

func TestNativeWinFspStructSizes(t *testing.T) {
	if got := unsafe.Sizeof(nativeVolumeParams{}); got != 504 {
		t.Fatalf("sizeof(nativeVolumeParams) = %d, want 504", got)
	}
	if got := unsafe.Sizeof(nativeFileSystemInterface{}); got != 64*unsafe.Sizeof(uintptr(0)) {
		t.Fatalf("sizeof(nativeFileSystemInterface) = %d, want %d", got, 64*unsafe.Sizeof(uintptr(0)))
	}
}

func TestNewNativeDirInfoCopiesNameWithoutNul(t *testing.T) {
	info := FileInfo{Name: "alpha", IsDirectory: true}
	dir, backing := newNativeDirInfo(info)
	if dir == nil {
		t.Fatalf("newNativeDirInfo() returned nil dir")
	}
	wantWords := len(syscall.StringToUTF16(info.Name)) - 1
	wantSize := 104 + wantWords*2
	if len(backing) != wantSize {
		t.Fatalf("len(backing) = %d, want %d", len(backing), wantSize)
	}
	if int(dir.Size) != wantSize {
		t.Fatalf("dir.Size = %d, want %d", dir.Size, wantSize)
	}
	nameWords := unsafe.Slice((*uint16)(unsafe.Pointer(&dir.FileNameBuf[0])), wantWords)
	if got := syscall.UTF16ToString(append([]uint16(nil), nameWords...)); got != info.Name {
		t.Fatalf("FileNameBuf = %q, want %q", got, info.Name)
	}
}

func TestWriteNativeDirInfoCopiesNameWithoutNul(t *testing.T) {
	info := FileInfo{Name: "beta.txt"}
	wantWords := len(syscall.StringToUTF16(info.Name)) - 1
	backing := make([]byte, 104+wantWords*2)
	writeNativeDirInfo((*nativeDirInfo)(unsafe.Pointer(&backing[0])), info)
	dir := (*nativeDirInfo)(unsafe.Pointer(&backing[0]))
	if int(dir.Size) != len(backing) {
		t.Fatalf("dir.Size = %d, want %d", dir.Size, len(backing))
	}
	nameWords := unsafe.Slice((*uint16)(unsafe.Pointer(&dir.FileNameBuf[0])), wantWords)
	if got := syscall.UTF16ToString(append([]uint16(nil), nameWords...)); got != info.Name {
		t.Fatalf("FileNameBuf = %q, want %q", got, info.Name)
	}
}
