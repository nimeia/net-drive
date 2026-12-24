package server

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestEditorSaveContractAtomicReplaceOverwriteAndShare(t *testing.T) {
	t.Run("atomic-replace", func(t *testing.T) {
		root := t.TempDir()
		target := filepath.Join(root, "saved.txt")
		if err := os.WriteFile(target, []byte("old-payload"), 0o644); err != nil {
			t.Fatalf("WriteFile(seed) error = %v", err)
		}
		backend, err := newMetadataBackend(root)
		if err != nil {
			t.Fatalf("newMetadataBackend() error = %v", err)
		}

		saveStarted := time.Now()
		_, tmpHandle, err := backend.CreateFile(backend.RootNodeID(), "saved.txt.tmp", false)
		if err != nil {
			t.Fatalf("CreateFile(temp) error = %v", err)
		}
		if _, _, err := backend.WriteFile(tmpHandle, 0, []byte("new-editor-bytes")); err != nil {
			t.Fatalf("WriteFile(temp) error = %v", err)
		}
		if err := backend.FlushHandle(tmpHandle); err != nil {
			t.Fatalf("FlushHandle(temp) error = %v", err)
		}
		if err := backend.CloseHandle(tmpHandle); err != nil {
			t.Fatalf("CloseHandle(temp) error = %v", err)
		}
		if _, err := backend.RenamePath(backend.RootNodeID(), "saved.txt.tmp", backend.RootNodeID(), "saved.txt", true); err != nil {
			t.Fatalf("RenamePath(replace) error = %v", err)
		}

		assertWorkspaceFile(t, root, "saved.txt", []byte("new-editor-bytes"), saveStarted)
		if _, err := os.Stat(filepath.Join(root, "saved.txt.tmp")); !os.IsNotExist(err) {
			t.Fatalf("temp name still present after replace: err=%v", err)
		}
		if _, err := backend.Lookup(backend.RootNodeID(), "saved.txt.tmp"); !isNotExist(err) {
			t.Fatalf("Lookup(temp) error = %v, want not exist", err)
		}
		entry, err := backend.Lookup(backend.RootNodeID(), "saved.txt")
		if err != nil {
			t.Fatalf("Lookup(target) error = %v", err)
		}
		if entry.Size != int64(len("new-editor-bytes")) {
			t.Fatalf("Lookup size = %d, want %d", entry.Size, len("new-editor-bytes"))
		}
		assertNodeModTime(t, entry.ModTime, saveStarted)
	})

	t.Run("overwrite-and-truncate", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("xxxxxxxxxx"), 0o644); err != nil {
			t.Fatalf("WriteFile(seed) error = %v", err)
		}
		backend, err := newMetadataBackend(root)
		if err != nil {
			t.Fatalf("newMetadataBackend() error = %v", err)
		}
		entry, err := backend.Lookup(backend.RootNodeID(), "notes.txt")
		if err != nil {
			t.Fatalf("Lookup() error = %v", err)
		}

		saveStarted := time.Now()
		handleID, _, err := backend.OpenFile(entry.NodeID, true, false)
		if err != nil {
			t.Fatalf("OpenFile(write) error = %v", err)
		}
		if _, _, err := backend.WriteFile(handleID, 0, []byte("abcdef")); err != nil {
			t.Fatalf("WriteFile() error = %v", err)
		}
		if size, err := backend.TruncateHandle(handleID, 3); err != nil || size != 3 {
			t.Fatalf("TruncateHandle() size=%d error=%v", size, err)
		}
		if err := backend.FlushHandle(handleID); err != nil {
			t.Fatalf("FlushHandle() error = %v", err)
		}
		if err := backend.CloseHandle(handleID); err != nil {
			t.Fatalf("CloseHandle() error = %v", err)
		}

		assertWorkspaceFile(t, root, "notes.txt", []byte("abc"), saveStarted)
		after, err := backend.Lookup(backend.RootNodeID(), "notes.txt")
		if err != nil {
			t.Fatalf("Lookup(after save) error = %v", err)
		}
		if after.Size != 3 {
			t.Fatalf("Lookup size = %d, want 3", after.Size)
		}
		readHandle, _, err := backend.OpenFile(after.NodeID, false, false)
		if err != nil {
			t.Fatalf("OpenFile(read) error = %v", err)
		}
		data, _, err := backend.ReadFile(readHandle, 0, 32)
		if err != nil {
			t.Fatalf("ReadFile() error = %v", err)
		}
		_ = backend.CloseHandle(readHandle)
		if string(data) != "abc" {
			t.Fatalf("ReadFile() = %q, want abc", data)
		}
		assertNodeModTime(t, after.ModTime, saveStarted)
	})

	t.Run("write-then-read-share", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "shared.txt"), []byte("seed-share"), 0o644); err != nil {
			t.Fatalf("WriteFile(seed) error = %v", err)
		}
		backend, err := newMetadataBackend(root)
		if err != nil {
			t.Fatalf("newMetadataBackend() error = %v", err)
		}
		entry, err := backend.Lookup(backend.RootNodeID(), "shared.txt")
		if err != nil {
			t.Fatalf("Lookup() error = %v", err)
		}

		writeHandle, size, err := backend.OpenFile(entry.NodeID, true, false)
		if err != nil {
			t.Fatalf("OpenFile(write) error = %v", err)
		}
		if size != int64(len("seed-share")) {
			t.Fatalf("OpenFile(write) size = %d, want %d", size, len("seed-share"))
		}
		if _, _, err := backend.WriteFile(writeHandle, 0, []byte("writer-bytes")); err != nil {
			t.Fatalf("WriteFile() error = %v", err)
		}

		readHandle, _, err := backend.OpenFile(entry.NodeID, false, false)
		if err != nil {
			t.Fatalf("OpenFile(read while write open) error = %v", err)
		}
		data, _, err := backend.ReadFile(readHandle, 0, 64)
		if err != nil {
			t.Fatalf("ReadFile(shared) error = %v", err)
		}
		if len(data) == 0 {
			t.Fatal("ReadFile(shared) returned empty data")
		}
		if err := backend.CloseHandle(readHandle); err != nil {
			t.Fatalf("CloseHandle(read) error = %v", err)
		}

		if err := backend.FlushHandle(writeHandle); err != nil {
			t.Fatalf("FlushHandle(write) error = %v", err)
		}
		if err := backend.CloseHandle(writeHandle); err != nil {
			t.Fatalf("CloseHandle(write) error = %v", err)
		}

		disk, err := os.ReadFile(filepath.Join(root, "shared.txt"))
		if err != nil {
			t.Fatalf("ReadFile(disk) error = %v", err)
		}
		if string(disk) != "writer-bytes" {
			t.Fatalf("shared open wiped writer data: disk=%q", disk)
		}
		after, err := backend.Lookup(backend.RootNodeID(), "shared.txt")
		if err != nil {
			t.Fatalf("Lookup(after share) error = %v", err)
		}
		if after.Size != int64(len("writer-bytes")) {
			t.Fatalf("Lookup size = %d, want %d", after.Size, len("writer-bytes"))
		}
	})

	t.Run("flush-then-lookup-size", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("old"), 0o644); err != nil {
			t.Fatalf("WriteFile(seed) error = %v", err)
		}
		backend, err := newMetadataBackend(root)
		if err != nil {
			t.Fatalf("newMetadataBackend() error = %v", err)
		}
		entry, err := backend.Lookup(backend.RootNodeID(), "notes.txt")
		if err != nil {
			t.Fatalf("Lookup() error = %v", err)
		}
		saveStarted := time.Now()
		handleID, _, err := backend.OpenFile(entry.NodeID, true, false)
		if err != nil {
			t.Fatalf("OpenFile(write) error = %v", err)
		}
		payload := []byte("flushed-bytes")
		if _, _, err := backend.WriteFile(handleID, 0, payload); err != nil {
			t.Fatalf("WriteFile() error = %v", err)
		}
		if err := backend.FlushHandle(handleID); err != nil {
			t.Fatalf("FlushHandle() error = %v", err)
		}
		after, err := backend.Lookup(backend.RootNodeID(), "notes.txt")
		if err != nil {
			t.Fatalf("Lookup(after flush) error = %v", err)
		}
		if after.Size != int64(len(payload)) {
			t.Fatalf("Lookup size after flush = %d, want %d", after.Size, len(payload))
		}
		assertNodeModTime(t, after.ModTime, saveStarted)
		if err := backend.CloseHandle(handleID); err != nil {
			t.Fatalf("CloseHandle() error = %v", err)
		}
	})

	t.Run("parallel-getattr-during-write", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "shared.txt"), []byte("seed"), 0o644); err != nil {
			t.Fatalf("WriteFile(seed) error = %v", err)
		}
		backend, err := newMetadataBackend(root)
		if err != nil {
			t.Fatalf("newMetadataBackend() error = %v", err)
		}
		entry, err := backend.Lookup(backend.RootNodeID(), "shared.txt")
		if err != nil {
			t.Fatalf("Lookup() error = %v", err)
		}
		handleID, _, err := backend.OpenFile(entry.NodeID, true, false)
		if err != nil {
			t.Fatalf("OpenFile(write) error = %v", err)
		}
		if _, _, err := backend.WriteFile(handleID, 0, []byte("writer-bytes")); err != nil {
			t.Fatalf("WriteFile() error = %v", err)
		}

		done := make(chan error, 8)
		for i := 0; i < 8; i++ {
			go func() {
				_, err := backend.Lookup(backend.RootNodeID(), "shared.txt")
				done <- err
			}()
		}
		for i := 0; i < 8; i++ {
			if err := <-done; err != nil {
				t.Fatalf("Lookup while writer open: %v", err)
			}
		}
		readHandle, _, err := backend.OpenFile(entry.NodeID, false, false)
		if err != nil {
			t.Fatalf("OpenFile(read while write open) error = %v", err)
		}
		if err := backend.CloseHandle(readHandle); err != nil {
			t.Fatalf("CloseHandle(read) error = %v", err)
		}
		if err := backend.FlushHandle(handleID); err != nil {
			t.Fatalf("FlushHandle() error = %v", err)
		}
		if err := backend.CloseHandle(handleID); err != nil {
			t.Fatalf("CloseHandle(write) error = %v", err)
		}
	})

	t.Run("rename-replace-while-destination-open", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "saved.txt"), []byte("old-payload"), 0o644); err != nil {
			t.Fatalf("WriteFile(seed) error = %v", err)
		}
		backend, err := newMetadataBackend(root)
		if err != nil {
			t.Fatalf("newMetadataBackend() error = %v", err)
		}
		dest, err := backend.Lookup(backend.RootNodeID(), "saved.txt")
		if err != nil {
			t.Fatalf("Lookup(dest) error = %v", err)
		}
		openDest, _, err := backend.OpenFile(dest.NodeID, false, false)
		if err != nil {
			t.Fatalf("OpenFile(dest) error = %v", err)
		}
		_, tmpHandle, err := backend.CreateFile(backend.RootNodeID(), "saved.txt.tmp", false)
		if err != nil {
			t.Fatalf("CreateFile(temp) error = %v", err)
		}
		if _, _, err := backend.WriteFile(tmpHandle, 0, []byte("new-editor-bytes")); err != nil {
			t.Fatalf("WriteFile(temp) error = %v", err)
		}
		if err := backend.FlushHandle(tmpHandle); err != nil {
			t.Fatalf("FlushHandle(temp) error = %v", err)
		}
		if err := backend.CloseHandle(tmpHandle); err != nil {
			t.Fatalf("CloseHandle(temp) error = %v", err)
		}
		if _, err := backend.RenamePath(backend.RootNodeID(), "saved.txt.tmp", backend.RootNodeID(), "saved.txt", true); err != nil {
			t.Fatalf("RenamePath(replace while dest open) error = %v", err)
		}
		if _, err := backend.Lookup(backend.RootNodeID(), "saved.txt.tmp"); !isNotExist(err) {
			t.Fatalf("Lookup(temp) error = %v, want not exist", err)
		}
		after, err := backend.Lookup(backend.RootNodeID(), "saved.txt")
		if err != nil {
			t.Fatalf("Lookup(target) error = %v", err)
		}
		if after.Size != int64(len("new-editor-bytes")) {
			t.Fatalf("Lookup size = %d, want %d", after.Size, len("new-editor-bytes"))
		}
		if err := backend.CloseHandle(openDest); err != nil {
			t.Fatalf("CloseHandle(dest) error = %v", err)
		}
	})
}

func assertWorkspaceFile(t *testing.T, root, name string, want []byte, saveStarted time.Time) {
	t.Helper()
	path := filepath.Join(root, name)
	disk, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("os.ReadFile(%s) error = %v", name, err)
	}
	if string(disk) != string(want) {
		t.Fatalf("workspace %s = %q, want %q", name, disk, want)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("os.Stat(%s) error = %v", name, err)
	}
	if info.Size() != int64(len(want)) {
		t.Fatalf("os.Stat(%s) size = %d, want %d", name, info.Size(), len(want))
	}
	if info.ModTime().Before(saveStarted.Add(-2 * time.Second)) {
		t.Fatalf("os.Stat(%s) mtime %v older than save %v", name, info.ModTime(), saveStarted)
	}
}

func assertNodeModTime(t *testing.T, modTime string, saveStarted time.Time) {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, modTime)
	if err != nil {
		t.Fatalf("parse ModTime %q: %v", modTime, err)
	}
	if parsed.Before(saveStarted.UTC().Add(-2 * time.Second)) {
		t.Fatalf("NodeInfo.ModTime %v older than save %v", parsed, saveStarted)
	}
}
