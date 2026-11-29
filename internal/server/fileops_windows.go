//go:build windows

package server

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

const (
	moveFileReplaceExisting  = 0x1
	moveFileWriteThrough     = 0x8
	deleteAccess             = 0x00010000
	fileRenameInfoEx         = 22
	fileRenameReplace        = 0x00000001
	fileRenamePOSIXSemantics = 0x00000002
)

var (
	moveFileExW                 = syscall.NewLazyDLL("kernel32.dll").NewProc("MoveFileExW")
	setFileInformationByHandleW = syscall.NewLazyDLL("kernel32.dll").NewProc("SetFileInformationByHandle")
)

// Windows file creation is case-insensitive, so an exclusive create reports
// an existing different-case name without a directory listing.
func createNeedsCaseProbe(overwrite bool) bool {
	return overwrite
}

func openFileShared(path string, flag int, perm os.FileMode) (*os.File, error) {
	_ = perm
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	access := uint32(syscall.GENERIC_READ)
	switch flag & (os.O_WRONLY | os.O_RDWR) {
	case os.O_WRONLY:
		access = syscall.GENERIC_WRITE
	case os.O_RDWR:
		access = syscall.GENERIC_READ | syscall.GENERIC_WRITE
	}
	createMode := uint32(syscall.OPEN_EXISTING)
	switch {
	case flag&(os.O_CREATE|os.O_EXCL) == os.O_CREATE|os.O_EXCL:
		createMode = syscall.CREATE_NEW
	case flag&os.O_CREATE != 0:
		createMode = syscall.OPEN_ALWAYS
	}
	handle, err := syscall.CreateFile(
		name,
		access,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil,
		createMode,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(handle), path)
	if file == nil {
		_ = syscall.CloseHandle(handle)
		return nil, syscall.EINVAL
	}
	if flag&os.O_TRUNC != 0 {
		if err := file.Truncate(0); err != nil {
			_ = file.Close()
			return nil, err
		}
	}
	return file, nil
}

func renamePathOS(src, dst string, replace bool) error {
	if src != dst && strings.EqualFold(filepath.Clean(src), filepath.Clean(dst)) {
		tempPath, err := unusedCaseRenamePath(filepath.Dir(src))
		if err != nil {
			return err
		}
		if err := moveFileEx(src, tempPath, false); err != nil {
			return err
		}
		if err := moveFileEx(tempPath, dst, false); err != nil {
			_ = moveFileEx(tempPath, src, false)
			return err
		}
		return nil
	}
	if replace {
		if err := renamePathByHandle(src, dst); err == nil {
			return nil
		}
	}
	return moveFileEx(src, dst, replace)
}

func renamePathByHandle(src, dst string) error {
	sourceName, err := syscall.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	handle, err := syscall.CreateFile(
		sourceName,
		deleteAccess|syscall.SYNCHRONIZE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(handle)

	targetName, err := syscall.UTF16FromString(dst)
	if err != nil {
		return err
	}
	targetName = targetName[:len(targetName)-1]

	pointerSize := int(unsafe.Sizeof(uintptr(0)))
	rootOffset := (4 + pointerSize - 1) &^ (pointerSize - 1)
	nameLengthOffset := rootOffset + pointerSize
	nameOffset := nameLengthOffset + 4
	info := make([]byte, nameOffset+len(targetName)*2)
	binary.LittleEndian.PutUint32(info[0:4], fileRenameReplace|fileRenamePOSIXSemantics)
	binary.LittleEndian.PutUint32(info[nameLengthOffset:nameOffset], uint32(len(targetName)*2))
	for i, value := range targetName {
		binary.LittleEndian.PutUint16(info[nameOffset+i*2:], value)
	}

	ok, _, callErr := setFileInformationByHandleW.Call(
		uintptr(handle),
		fileRenameInfoEx,
		uintptr(unsafe.Pointer(&info[0])),
		uintptr(len(info)),
	)
	runtime.KeepAlive(info)
	if ok != 0 {
		return nil
	}
	if callErr != nil && callErr != syscall.Errno(0) {
		return callErr
	}
	return syscall.EINVAL
}

func moveFileEx(src, dst string, replace bool) error {
	from, err := syscall.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	to, err := syscall.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	flags := uintptr(moveFileWriteThrough)
	if replace {
		flags |= moveFileReplaceExisting
	}
	ok, _, callErr := moveFileExW.Call(
		uintptr(unsafe.Pointer(from)),
		uintptr(unsafe.Pointer(to)),
		flags,
	)
	if ok != 0 {
		return nil
	}
	if callErr != nil && callErr != syscall.Errno(0) {
		return callErr
	}
	return syscall.EINVAL
}

func unusedCaseRenamePath(dir string) (string, error) {
	var suffix [8]byte
	for range 16 {
		if _, err := rand.Read(suffix[:]); err != nil {
			return "", err
		}
		candidate := filepath.Join(dir, ".devmount-case-"+hex.EncodeToString(suffix[:]))
		if _, err := os.Lstat(candidate); os.IsNotExist(err) {
			return candidate, nil
		}
	}
	return "", syscall.ERROR_ALREADY_EXISTS
}
