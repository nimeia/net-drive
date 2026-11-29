package server

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestMetadataBackendCreateOverwriteAndAlreadyExists(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "dup.txt")
	if err := os.WriteFile(path, []byte("original"), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatalf("newMetadataBackend() error = %v", err)
	}

	if _, _, err := backend.CreateFile(backend.RootNodeID(), "DUP.TXT", false); !errors.Is(err, errAlreadyExists) {
		t.Fatalf("CreateFile(no-overwrite) error = %v, want errAlreadyExists", err)
	}

	entry, handleID, err := backend.CreateFile(backend.RootNodeID(), "DUP.TXT", true)
	if err != nil {
		t.Fatalf("CreateFile(overwrite) error = %v", err)
	}
	if entry.Name != "dup.txt" {
		t.Fatalf("entry name = %q, want dup.txt", entry.Name)
	}
	if err := backend.CloseHandle(handleID); err != nil {
		t.Fatalf("CloseHandle() error = %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(path) error = %v", err)
	}
	if len(data) != 0 {
		t.Fatalf("overwritten file size = %d, want 0", len(data))
	}
}

func TestMetadataBackendCaseOnlyRename(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "readme.md"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	renamed, err := backend.RenamePath(backend.RootNodeID(), "README.MD", backend.RootNodeID(), "README.md", false)
	if err != nil {
		t.Fatalf("RenamePath(case-only) error = %v", err)
	}
	if renamed.Name != "README.md" {
		t.Fatalf("RenamePath(case-only) entry = %+v", renamed)
	}
	if _, err := backend.Lookup(backend.RootNodeID(), "readme.md"); err != nil {
		t.Fatalf("case-insensitive Lookup() after rename error = %v", err)
	}
}

func TestMetadataBackendReplacedDestinationHandleCannotDeleteNewTarget(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "source.txt"), []byte("source"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "target.txt"), []byte("old-target"), 0o644); err != nil {
		t.Fatal(err)
	}
	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	target, err := backend.Lookup(backend.RootNodeID(), "target.txt")
	if err != nil {
		t.Fatal(err)
	}
	targetHandle, _, err := backend.OpenFile(target.NodeID, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := backend.SetDeleteOnClose(targetHandle, true); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.RenamePath(backend.RootNodeID(), "source.txt", backend.RootNodeID(), "target.txt", true); err != nil {
		t.Fatalf("RenamePath(replace) error = %v", err)
	}
	if err := backend.CloseHandle(targetHandle); err != nil {
		t.Fatalf("CloseHandle(replaced target) error = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "target.txt"))
	if err != nil {
		t.Fatalf("ReadFile(new target) error = %v", err)
	}
	if string(data) != "source" {
		t.Fatalf("new target data = %q, want source", data)
	}
}

func TestMetadataBackendDirectoryLifecycle(t *testing.T) {
	root := t.TempDir()
	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatalf("newMetadataBackend() error = %v", err)
	}

	entry, err := backend.CreateDirectory(backend.RootNodeID(), "generated")
	if err != nil {
		t.Fatalf("CreateDirectory() error = %v", err)
	}
	if entry.FileType != "directory" {
		t.Fatalf("CreateDirectory() entry = %+v", entry)
	}
	if _, err := backend.CreateDirectory(backend.RootNodeID(), "GENERATED"); !errors.Is(err, errAlreadyExists) {
		t.Fatalf("duplicate CreateDirectory() error = %v, want errAlreadyExists", err)
	}
	if err := os.WriteFile(filepath.Join(root, "generated", "child.txt"), []byte("data"), 0o644); err != nil {
		t.Fatalf("WriteFile(child) error = %v", err)
	}
	if err := backend.RemoveDirectory(backend.RootNodeID(), "generated"); !errors.Is(err, errDirectoryNotEmpty) {
		t.Fatalf("RemoveDirectory(non-empty) error = %v, want errDirectoryNotEmpty", err)
	}
	if err := os.Remove(filepath.Join(root, "generated", "child.txt")); err != nil {
		t.Fatalf("Remove(child) error = %v", err)
	}
	if err := backend.RemoveDirectory(backend.RootNodeID(), "GENERATED"); err != nil {
		t.Fatalf("RemoveDirectory(empty) error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "generated")); !os.IsNotExist(err) {
		t.Fatalf("Stat(removed directory) error = %v, want not-exist", err)
	}
}

func TestMetadataBackendHandleRecoveryIsIdempotent(t *testing.T) {
	root := t.TempDir()
	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	const sessionID = 77
	entry, previousHandleID, err := backend.CreateFileForSession(sessionID, backend.RootNodeID(), "recover.txt", false)
	if err != nil {
		t.Fatalf("CreateFileForSession() error = %v", err)
	}
	firstHandleID, _, err := backend.RecoverFileHandleForSession(sessionID, previousHandleID, entry.NodeID, true, true)
	if err != nil {
		t.Fatalf("first RecoverFileHandleForSession() error = %v", err)
	}
	secondHandleID, _, err := backend.RecoverFileHandleForSession(sessionID, previousHandleID, entry.NodeID, true, true)
	if err != nil {
		t.Fatalf("second RecoverFileHandleForSession() error = %v", err)
	}
	if firstHandleID != secondHandleID {
		t.Fatalf("recovered handle ids = %d and %d, want idempotent result", firstHandleID, secondHandleID)
	}
	_, handles, _ := backend.ObjectCounts()
	if handles != 1 {
		t.Fatalf("open handle count = %d, want 1", handles)
	}
	if err := backend.CloseHandleForSession(sessionID, firstHandleID); err != nil {
		t.Fatalf("CloseHandleForSession() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "recover.txt")); !os.IsNotExist(err) {
		t.Fatalf("delete-on-close stat error = %v, want not-exist", err)
	}
}

func TestMetadataBackendCloseSessionHonorsDeleteOnClose(t *testing.T) {
	root := t.TempDir()
	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	const sessionID = 88
	_, handleID, err := backend.CreateFileForSession(sessionID, backend.RootNodeID(), "session-temp.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := backend.SetDeleteOnCloseForSession(sessionID, handleID, true); err != nil {
		t.Fatal(err)
	}
	backend.CloseSession(sessionID)
	if _, err := os.Stat(filepath.Join(root, "session-temp.txt")); !os.IsNotExist(err) {
		t.Fatalf("delete-on-close stat error = %v, want not-exist", err)
	}
	_, handles, _ := backend.ObjectCounts()
	if handles != 0 {
		t.Fatalf("open handles after CloseSession = %d, want 0", handles)
	}
}

func TestMetadataBackendDirectoryCursorRecoveryIsIdempotent(t *testing.T) {
	root := t.TempDir()
	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	const sessionID = 99
	previousCursorID, err := backend.OpenDirForSession(sessionID, backend.RootNodeID())
	if err != nil {
		t.Fatal(err)
	}
	firstCursorID, err := backend.RecoverDirCursorForSession(sessionID, previousCursorID, backend.RootNodeID())
	if err != nil {
		t.Fatal(err)
	}
	secondCursorID, err := backend.RecoverDirCursorForSession(sessionID, previousCursorID, backend.RootNodeID())
	if err != nil {
		t.Fatal(err)
	}
	if firstCursorID != secondCursorID {
		t.Fatalf("recovered cursor ids = %d and %d, want idempotent result", firstCursorID, secondCursorID)
	}
	_, _, cursors := backend.ObjectCounts()
	if cursors != 1 {
		t.Fatalf("cursor count = %d, want 1", cursors)
	}
	if err := backend.CloseDirForSession(sessionID, firstCursorID); err != nil {
		t.Fatal(err)
	}
}

func TestMetadataBackendOpenDirFileAndOpenFileDirErrors(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "hello.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if err := os.Mkdir(filepath.Join(root, "nested"), 0o755); err != nil {
		t.Fatalf("Mkdir() error = %v", err)
	}

	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatalf("newMetadataBackend() error = %v", err)
	}

	fileNode, err := backend.Lookup(backend.RootNodeID(), "hello.txt")
	if err != nil {
		t.Fatalf("Lookup(file) error = %v", err)
	}
	if _, err := backend.OpenDir(fileNode.NodeID); !isNotDir(err) {
		t.Fatalf("OpenDir(file) error = %v, want not-dir", err)
	}

	dirNode, err := backend.Lookup(backend.RootNodeID(), "nested")
	if err != nil {
		t.Fatalf("Lookup(dir) error = %v", err)
	}
	if _, _, err := backend.OpenFile(dirNode.NodeID, false, false); !isDir(err) {
		t.Fatalf("OpenFile(dir) error = %v, want is-dir", err)
	}
}

func TestMetadataBackendRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("outside"), 0o644); err != nil {
		t.Fatalf("WriteFile(outside) error = %v", err)
	}
	link := filepath.Join(root, "escape.txt")
	if err := os.Symlink(outsideFile, link); err != nil {
		if symlinkCreateDenied(err) {
			t.Skipf("symlink creation is privilege-denied: %v", err)
		}
		t.Fatalf("Symlink() error = %v", err)
	}
	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatalf("newMetadataBackend() error = %v", err)
	}
	if _, err := backend.Lookup(backend.RootNodeID(), "escape.txt"); !errors.Is(err, errAccessDenied) {
		t.Fatalf("Lookup(symlink escape) error = %v, want access denied", err)
	}
}

func TestMetadataBackendOverwriteCreateRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.txt")
	const original = "outside-bytes"
	if err := os.WriteFile(outsideFile, []byte(original), 0o644); err != nil {
		t.Fatalf("WriteFile(outside) error = %v", err)
	}
	link := filepath.Join(root, "escape.txt")
	if err := os.Symlink(outsideFile, link); err != nil {
		if symlinkCreateDenied(err) {
			t.Skipf("symlink creation is privilege-denied: %v", err)
		}
		t.Fatalf("Symlink() error = %v", err)
	}
	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatalf("newMetadataBackend() error = %v", err)
	}
	_, _, createErr := backend.CreateFile(backend.RootNodeID(), "escape.txt", true)
	if !errors.Is(createErr, errAccessDenied) {
		t.Fatalf("CreateFile(overwrite symlink) error = %v, want errAccessDenied", createErr)
	}
	got, err := os.ReadFile(outsideFile)
	if err != nil {
		t.Fatalf("ReadFile(outside) error = %v", err)
	}
	if string(got) != original {
		t.Fatalf("outside file = %q, want %q", got, original)
	}
	t.Logf("overwrite-create error=%v outside=%q unchanged", createErr, got)
}

func symlinkCreateDenied(err error) bool {
	if os.IsPermission(err) {
		return true
	}
	var errno syscall.Errno
	// Windows ERROR_PRIVILEGE_NOT_HELD. Creating a symlink without
	// SeCreateSymbolicLinkPrivilege or Developer Mode returns this.
	return errors.As(err, &errno) && errno == 1314
}

func TestMetadataBackendInvalidHandleAndReadOnlyWriteErrors(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "hello.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatalf("newMetadataBackend() error = %v", err)
	}

	fileNode, err := backend.Lookup(backend.RootNodeID(), "hello.txt")
	if err != nil {
		t.Fatalf("Lookup() error = %v", err)
	}
	readHandle, _, err := backend.OpenFile(fileNode.NodeID, false, false)
	if err != nil {
		t.Fatalf("OpenFile(read-only) error = %v", err)
	}
	defer func() { _ = backend.CloseHandle(readHandle) }()

	if _, _, err := backend.WriteFile(readHandle, 0, []byte("x")); !errors.Is(err, errAccessDenied) {
		t.Fatalf("WriteFile(read-only) error = %v, want errAccessDenied", err)
	}
	if _, _, err := backend.ReadFile(999999, 0, 16); !errors.Is(err, errInvalidHandle) {
		t.Fatalf("ReadFile(invalid) error = %v, want errInvalidHandle", err)
	}
	if err := backend.FlushHandle(999999); !errors.Is(err, errInvalidHandle) {
		t.Fatalf("FlushHandle(invalid) error = %v, want errInvalidHandle", err)
	}
	if _, err := backend.TruncateHandle(999999, 1); !errors.Is(err, errInvalidHandle) {
		t.Fatalf("TruncateHandle(invalid) error = %v, want errInvalidHandle", err)
	}
	if err := backend.CloseHandle(999999); !errors.Is(err, errInvalidHandle) {
		t.Fatalf("CloseHandle(invalid) error = %v, want errInvalidHandle", err)
	}
}

func TestMetadataBackendReadDirPaginationAndCursorBounds(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"c.txt", "a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0o644); err != nil {
			t.Fatalf("WriteFile(%s) error = %v", name, err)
		}
	}

	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatalf("newMetadataBackend() error = %v", err)
	}

	cursorID, err := backend.OpenDir(backend.RootNodeID())
	if err != nil {
		t.Fatalf("OpenDir() error = %v", err)
	}

	page1, err := backend.ReadDir(cursorID, 0, 2)
	if err != nil {
		t.Fatalf("ReadDir(page1) error = %v", err)
	}
	if len(page1.Entries) != 2 || page1.EOF {
		t.Fatalf("page1 entries=%d eof=%v, want 2,false", len(page1.Entries), page1.EOF)
	}
	if got := []string{page1.Entries[0].Name, page1.Entries[1].Name}; got[0] != "a.txt" || got[1] != "b.txt" {
		t.Fatalf("page1 names = %v, want [a.txt b.txt]", got)
	}

	page2, err := backend.ReadDir(cursorID, page1.NextCookie, 2)
	if err != nil {
		t.Fatalf("ReadDir(page2) error = %v", err)
	}
	if len(page2.Entries) != 1 || !page2.EOF || page2.Entries[0].Name != "c.txt" {
		t.Fatalf("page2 = %+v, want single c.txt and EOF", page2)
	}

	page3, err := backend.ReadDir(cursorID, 99, 2)
	if err != nil {
		t.Fatalf("ReadDir(page3) error = %v", err)
	}
	if len(page3.Entries) != 0 || !page3.EOF {
		t.Fatalf("page3 entries=%d eof=%v, want 0,true", len(page3.Entries), page3.EOF)
	}

	if _, err := backend.ReadDir(999999, 0, 1); !os.IsNotExist(err) {
		t.Fatalf("ReadDir(invalid cursor) error = %v, want os.ErrNotExist", err)
	}
}

func TestMetadataBackendCloseDirReleasesCursor(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatalf("WriteFile(a.txt) error = %v", err)
	}

	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatalf("newMetadataBackend() error = %v", err)
	}

	cursorID, err := backend.OpenDir(backend.RootNodeID())
	if err != nil {
		t.Fatalf("OpenDir() error = %v", err)
	}
	if got := backend.RuntimeSnapshot().DirCursors; got != 1 {
		t.Fatalf("RuntimeSnapshot().DirCursors = %d, want 1", got)
	}
	if err := backend.CloseDir(cursorID); err != nil {
		t.Fatalf("CloseDir() error = %v", err)
	}
	if got := backend.RuntimeSnapshot().DirCursors; got != 0 {
		t.Fatalf("RuntimeSnapshot().DirCursors = %d, want 0", got)
	}
	if _, err := backend.ReadDir(cursorID, 0, 1); !os.IsNotExist(err) {
		t.Fatalf("ReadDir(closed cursor) error = %v, want os.ErrNotExist", err)
	}
	if err := backend.CloseDir(cursorID); !os.IsNotExist(err) {
		t.Fatalf("CloseDir(closed cursor) error = %v, want os.ErrNotExist", err)
	}
}

func TestMetadataBackendSparseWriteAndCrossDirectoryRename(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatalf("Mkdir(src) error = %v", err)
	}
	if err := os.Mkdir(filepath.Join(root, "dst"), 0o755); err != nil {
		t.Fatalf("Mkdir(dst) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "dst", "existing.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatalf("WriteFile(existing) error = %v", err)
	}

	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatalf("newMetadataBackend() error = %v", err)
	}

	srcDir, err := backend.Lookup(backend.RootNodeID(), "src")
	if err != nil {
		t.Fatalf("Lookup(src) error = %v", err)
	}
	dstDir, err := backend.Lookup(backend.RootNodeID(), "dst")
	if err != nil {
		t.Fatalf("Lookup(dst) error = %v", err)
	}

	_, handleID, err := backend.CreateFile(srcDir.NodeID, "sparse.bin", false)
	if err != nil {
		t.Fatalf("CreateFile(sparse.bin) error = %v", err)
	}
	if _, size, err := backend.WriteFile(handleID, 5, []byte("xy")); err != nil || size != 7 {
		t.Fatalf("WriteFile(sparse) error=%v size=%d, want size 7", err, size)
	}
	if err := backend.FlushHandle(handleID); err != nil {
		t.Fatalf("FlushHandle(sparse) error = %v", err)
	}
	if err := backend.CloseHandle(handleID); err != nil {
		t.Fatalf("CloseHandle(sparse) error = %v", err)
	}

	updatedEntry, err := backend.Lookup(srcDir.NodeID, "sparse.bin")
	if err != nil {
		t.Fatalf("Lookup(updated sparse.bin) error = %v", err)
	}
	readHandle, _, err := backend.OpenFile(updatedEntry.NodeID, false, false)
	if err != nil {
		t.Fatalf("OpenFile(sparse read) error = %v", err)
	}
	data, eof, err := backend.ReadFile(readHandle, 0, 16)
	if err != nil {
		t.Fatalf("ReadFile(sparse) error = %v", err)
	}
	if !eof || len(data) != 7 || data[5] != 'x' || data[6] != 'y' {
		t.Fatalf("sparse read = %v eof=%v, want len=7 ..xy", data, eof)
	}
	for i := 0; i < 5; i++ {
		if data[i] != 0 {
			t.Fatalf("sparse hole byte[%d] = %d, want 0", i, data[i])
		}
	}
	if err := backend.CloseHandle(readHandle); err != nil {
		t.Fatalf("CloseHandle(sparse read) error = %v", err)
	}

	if _, err := backend.RenamePath(srcDir.NodeID, "sparse.bin", dstDir.NodeID, "existing.txt", false); !errors.Is(err, errAlreadyExists) {
		t.Fatalf("RenamePath(no replace) error = %v, want errAlreadyExists", err)
	}
	renamed, err := backend.RenamePath(srcDir.NodeID, "sparse.bin", dstDir.NodeID, "existing.txt", true)
	if err != nil {
		t.Fatalf("RenamePath(replace) error = %v", err)
	}
	if renamed.ParentNodeID != dstDir.NodeID || renamed.Name != "existing.txt" {
		t.Fatalf("renamed entry = %+v, want dst/existing.txt", renamed)
	}
	if _, err := backend.Lookup(srcDir.NodeID, "sparse.bin"); !os.IsNotExist(err) {
		t.Fatalf("Lookup(old path) error = %v, want os.ErrNotExist", err)
	}
}
