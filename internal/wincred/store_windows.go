//go:build windows

package wincred

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modadvapi32    = windows.NewLazySystemDLL("advapi32.dll")
	procCredWrite  = modadvapi32.NewProc("CredWriteW")
	procCredRead   = modadvapi32.NewProc("CredReadW")
	procCredDelete = modadvapi32.NewProc("CredDeleteW")
	procCredFree   = modadvapi32.NewProc("CredFree")
)

const (
	credTypeGeneric        = 1
	credPersistLocalMachine = 2
)

type nativeCredential struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        windows.Filetime
	CredentialBlobSize uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         uintptr
	TargetAlias        *uint16
	UserName           *uint16
}

func bindNative(store *Store) {
	store.put = credPut
	store.get = credGet
	store.del = credDelete
}

func credPut(target, secret string) error {
	targetPtr, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	userPtr, _ := syscall.UTF16PtrFromString("devmount")
	commentPtr, _ := syscall.UTF16PtrFromString("Developer Mount workspace token")
	blob := []byte(secret)
	var blobPtr *byte
	if len(blob) > 0 {
		blobPtr = &blob[0]
	}
	cred := nativeCredential{
		Type:               credTypeGeneric,
		TargetName:         targetPtr,
		Comment:            commentPtr,
		CredentialBlobSize: uint32(len(blob)),
		CredentialBlob:     blobPtr,
		Persist:            credPersistLocalMachine,
		UserName:           userPtr,
	}
	r1, _, callErr := procCredWrite.Call(uintptr(unsafe.Pointer(&cred)), 0)
	if r1 == 0 {
		return callErr
	}
	return nil
}

func credGet(target string) (string, bool, error) {
	targetPtr, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return "", false, err
	}
	var cred *nativeCredential
	r1, _, callErr := procCredRead.Call(uintptr(unsafe.Pointer(targetPtr)), credTypeGeneric, 0, uintptr(unsafe.Pointer(&cred)))
	if r1 == 0 {
		if callErr == windows.ERROR_NOT_FOUND {
			return "", false, nil
		}
		return "", false, callErr
	}
	defer procCredFree.Call(uintptr(unsafe.Pointer(cred)))
	if cred == nil || cred.CredentialBlob == nil || cred.CredentialBlobSize == 0 {
		return "", true, nil
	}
	blob := unsafe.Slice(cred.CredentialBlob, cred.CredentialBlobSize)
	copied := append([]byte(nil), blob...)
	return string(copied), true, nil
}

func credDelete(target string) error {
	targetPtr, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	r1, _, callErr := procCredDelete.Call(uintptr(unsafe.Pointer(targetPtr)), credTypeGeneric, 0)
	if r1 == 0 {
		if callErr == windows.ERROR_NOT_FOUND {
			return nil
		}
		return callErr
	}
	return nil
}
