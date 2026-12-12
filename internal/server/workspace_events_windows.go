//go:build windows

package server

import (
	"encoding/binary"
	"runtime"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// nil batches request reconciliation (initial handoff or OS buffer overflow).
// Closing the channel asks the consumer to fall back to periodic scans.
func workspaceEvents(root string, stop <-chan struct{}) <-chan []string {
	path, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return nil
	}
	dir, err := windows.CreateFile(path, windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return nil
	}
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(dir)
		return nil
	}
	batches := make(chan []string, 8)
	go func() {
		defer close(batches)
		defer windows.CloseHandle(dir)
		defer windows.CloseHandle(event)
		notify := func(paths []string) bool {
			select {
			case batches <- paths:
				return true
			case <-stop:
				return false
			}
		}
		const mask = windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_DIR_NAME |
			windows.FILE_NOTIFY_CHANGE_ATTRIBUTES | windows.FILE_NOTIFY_CHANGE_SIZE | windows.FILE_NOTIFY_CHANGE_LAST_WRITE
		buf := make([]byte, 64<<10)
		var op windows.Overlapped
		// Both pointers remain in use by the kernel until completion or cancellation.
		var pinned runtime.Pinner
		pinned.Pin(&buf[0])
		pinned.Pin(&op)
		defer pinned.Unpin()
		first := true
		for {
			select {
			case <-stop:
				return
			default:
			}
			op = windows.Overlapped{HEvent: event}
			if windows.ResetEvent(event) != nil {
				return
			}
			err := windows.ReadDirectoryChanges(dir, &buf[0], uint32(len(buf)), true, mask, nil, &op, 0)
			if err != nil && err != windows.ERROR_IO_PENDING {
				return
			}
			if first {
				// The channel is empty until this initial signal. Cover changes
				// between Initialize and arming the native directory notification.
				batches <- nil
				first = false
			}
			var n uint32
			for {
				state, err := windows.WaitForSingleObject(event, 100)
				if err == nil && state == windows.WAIT_OBJECT_0 {
					break
				}
				if err == nil && state == uint32(windows.WAIT_TIMEOUT) {
					select {
					case <-stop:
					default:
						continue
					}
				}
				_ = windows.CancelIoEx(dir, &op)
				_ = windows.GetOverlappedResult(dir, &op, &n, true)
				return
			}
			if err := windows.GetOverlappedResult(dir, &op, &n, true); err != nil {
				return
			}
			if n > uint32(len(buf)) || !notify(changedPaths(buf[:n])) {
				return
			}
		}
	}()
	return batches
}

// A FILE_NOTIFY_INFORMATION record has an offset, action and UTF-16 byte
// length followed by the name. A malformed batch must never be partly applied.
func changedPaths(buf []byte) []string {
	var paths []string
	for len(buf) >= 12 {
		next := binary.LittleEndian.Uint32(buf)
		n := binary.LittleEndian.Uint32(buf[8:])
		if n == 0 || n%2 != 0 || n > uint32(len(buf)-12) {
			return nil
		}
		name := make([]uint16, n/2)
		for i := range name {
			name[i] = binary.LittleEndian.Uint16(buf[12+2*i:])
		}
		paths = append(paths, string(utf16.Decode(name)))
		if next == 0 {
			return paths
		}
		if next < n+12 || next%4 != 0 || next > uint32(len(buf)) {
			return nil
		}
		buf = buf[next:]
	}
	return nil
}
