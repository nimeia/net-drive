package integration

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestEditorSaveContractThroughClient(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "saved.txt"), []byte("old-payload"), 0o644); err != nil {
		t.Fatalf("WriteFile(seed) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("xxxxxxxxxx"), 0o644); err != nil {
		t.Fatalf("WriteFile(notes seed) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "shared.txt"), []byte("seed-share"), 0o644); err != nil {
		t.Fatalf("WriteFile(shared seed) error = %v", err)
	}
	cli := newConnectedClient(t, root, 32)

	t.Run("atomic-replace", func(t *testing.T) {
		saveStarted := time.Now()
		tmp, err := cli.Create(cli.RootNodeID, "saved.txt.tmp", false)
		if err != nil {
			t.Fatalf("Create(temp) error = %v", err)
		}
		if _, err := cli.Write(tmp.HandleID, 0, []byte("new-editor-bytes")); err != nil {
			t.Fatalf("Write(temp) error = %v", err)
		}
		if _, err := cli.Flush(tmp.HandleID); err != nil {
			t.Fatalf("Flush(temp) error = %v", err)
		}
		if _, err := cli.CloseHandle(tmp.HandleID); err != nil {
			t.Fatalf("CloseHandle(temp) error = %v", err)
		}
		if _, err := cli.Rename(cli.RootNodeID, "saved.txt.tmp", cli.RootNodeID, "saved.txt", true); err != nil {
			t.Fatalf("Rename(replace) error = %v", err)
		}

		disk, err := os.ReadFile(filepath.Join(root, "saved.txt"))
		if err != nil {
			t.Fatalf("os.ReadFile(saved.txt) error = %v", err)
		}
		if string(disk) != "new-editor-bytes" {
			t.Fatalf("saved.txt disk = %q, want new-editor-bytes", disk)
		}
		if _, err := os.Stat(filepath.Join(root, "saved.txt.tmp")); !os.IsNotExist(err) {
			t.Fatalf("temp name still present: err=%v", err)
		}
		lookup, err := cli.Lookup(cli.RootNodeID, "saved.txt")
		if err != nil {
			t.Fatalf("Lookup(saved.txt) error = %v", err)
		}
		if lookup.Entry.Size != int64(len("new-editor-bytes")) {
			t.Fatalf("Lookup size = %d, want %d", lookup.Entry.Size, len("new-editor-bytes"))
		}
		parsed, err := time.Parse(time.RFC3339, lookup.Entry.ModTime)
		if err != nil {
			t.Fatalf("parse ModTime: %v", err)
		}
		if parsed.Before(saveStarted.UTC().Add(-2 * time.Second)) {
			t.Fatalf("ModTime %v older than save %v", parsed, saveStarted)
		}
		readOpen, err := cli.OpenRead(lookup.Entry.NodeID)
		if err != nil {
			t.Fatalf("OpenRead() error = %v", err)
		}
		read, err := cli.Read(readOpen.HandleID, 0, 64)
		if err != nil {
			t.Fatalf("Read() error = %v", err)
		}
		if _, err := cli.CloseHandle(readOpen.HandleID); err != nil {
			t.Fatalf("CloseHandle(read) error = %v", err)
		}
		if string(read.Data) != "new-editor-bytes" {
			t.Fatalf("Read() = %q, want new-editor-bytes", read.Data)
		}
	})

	t.Run("overwrite-and-truncate", func(t *testing.T) {
		lookup, err := cli.Lookup(cli.RootNodeID, "notes.txt")
		if err != nil {
			t.Fatalf("Lookup(notes.txt) error = %v", err)
		}
		saveStarted := time.Now()
		opened, err := cli.OpenWrite(lookup.Entry.NodeID, false)
		if err != nil {
			t.Fatalf("OpenWrite() error = %v", err)
		}
		if _, err := cli.Write(opened.HandleID, 0, []byte("abcdef")); err != nil {
			t.Fatalf("Write() error = %v", err)
		}
		truncated, err := cli.Truncate(opened.HandleID, 3)
		if err != nil {
			t.Fatalf("Truncate() error = %v", err)
		}
		if truncated.Size != 3 {
			t.Fatalf("Truncate size = %d, want 3", truncated.Size)
		}
		if _, err := cli.Flush(opened.HandleID); err != nil {
			t.Fatalf("Flush() error = %v", err)
		}
		if _, err := cli.CloseHandle(opened.HandleID); err != nil {
			t.Fatalf("CloseHandle() error = %v", err)
		}

		disk, err := os.ReadFile(filepath.Join(root, "notes.txt"))
		if err != nil {
			t.Fatalf("os.ReadFile(notes.txt) error = %v", err)
		}
		if string(disk) != "abc" {
			t.Fatalf("notes.txt disk = %q, want abc", disk)
		}
		after, err := cli.Lookup(cli.RootNodeID, "notes.txt")
		if err != nil {
			t.Fatalf("Lookup(after) error = %v", err)
		}
		if after.Entry.Size != 3 {
			t.Fatalf("Lookup size = %d, want 3", after.Entry.Size)
		}
		parsed, err := time.Parse(time.RFC3339, after.Entry.ModTime)
		if err != nil {
			t.Fatalf("parse ModTime: %v", err)
		}
		if parsed.Before(saveStarted.UTC().Add(-2 * time.Second)) {
			t.Fatalf("ModTime %v older than save %v", parsed, saveStarted)
		}
	})

	t.Run("write-then-read-share", func(t *testing.T) {
		lookup, err := cli.Lookup(cli.RootNodeID, "shared.txt")
		if err != nil {
			t.Fatalf("Lookup(shared.txt) error = %v", err)
		}
		writeOpen, err := cli.OpenWrite(lookup.Entry.NodeID, false)
		if err != nil {
			t.Fatalf("OpenWrite() error = %v", err)
		}
		if _, err := cli.Write(writeOpen.HandleID, 0, []byte("writer-bytes")); err != nil {
			t.Fatalf("Write() error = %v", err)
		}
		readOpen, err := cli.OpenRead(lookup.Entry.NodeID)
		if err != nil {
			t.Fatalf("OpenRead(while write open) error = %v", err)
		}
		read, err := cli.Read(readOpen.HandleID, 0, 64)
		if err != nil {
			t.Fatalf("Read(shared) error = %v", err)
		}
		if len(read.Data) == 0 {
			t.Fatal("Read(shared) returned empty data")
		}
		if _, err := cli.CloseHandle(readOpen.HandleID); err != nil {
			t.Fatalf("CloseHandle(read) error = %v", err)
		}
		if _, err := cli.Flush(writeOpen.HandleID); err != nil {
			t.Fatalf("Flush(write) error = %v", err)
		}
		if _, err := cli.CloseHandle(writeOpen.HandleID); err != nil {
			t.Fatalf("CloseHandle(write) error = %v", err)
		}
		disk, err := os.ReadFile(filepath.Join(root, "shared.txt"))
		if err != nil {
			t.Fatalf("os.ReadFile(shared.txt) error = %v", err)
		}
		if string(disk) != "writer-bytes" {
			t.Fatalf("shared open wiped writer data: disk=%q", disk)
		}
	})

	t.Run("flush-then-lookup-size", func(t *testing.T) {
		lookup, err := cli.Lookup(cli.RootNodeID, "notes.txt")
		if err != nil {
			t.Fatalf("Lookup(notes.txt) error = %v", err)
		}
		saveStarted := time.Now()
		opened, err := cli.OpenWrite(lookup.Entry.NodeID, false)
		if err != nil {
			t.Fatalf("OpenWrite() error = %v", err)
		}
		payload := []byte("flushed-bytes")
		if _, err := cli.Write(opened.HandleID, 0, payload); err != nil {
			t.Fatalf("Write() error = %v", err)
		}
		if _, err := cli.Flush(opened.HandleID); err != nil {
			t.Fatalf("Flush() error = %v", err)
		}
		after, err := cli.Lookup(cli.RootNodeID, "notes.txt")
		if err != nil {
			t.Fatalf("Lookup(after flush) error = %v", err)
		}
		if after.Entry.Size != int64(len(payload)) {
			t.Fatalf("Lookup size after flush = %d, want %d", after.Entry.Size, len(payload))
		}
		parsed, err := time.Parse(time.RFC3339, after.Entry.ModTime)
		if err != nil {
			t.Fatalf("parse ModTime: %v", err)
		}
		if parsed.Before(saveStarted.UTC().Add(-2 * time.Second)) {
			t.Fatalf("ModTime %v older than save %v", parsed, saveStarted)
		}
		if _, err := cli.CloseHandle(opened.HandleID); err != nil {
			t.Fatalf("CloseHandle() error = %v", err)
		}
	})

	t.Run("parallel-getattr-during-write", func(t *testing.T) {
		lookup, err := cli.Lookup(cli.RootNodeID, "shared.txt")
		if err != nil {
			t.Fatalf("Lookup(shared.txt) error = %v", err)
		}
		writeOpen, err := cli.OpenWrite(lookup.Entry.NodeID, false)
		if err != nil {
			t.Fatalf("OpenWrite() error = %v", err)
		}
		if _, err := cli.Write(writeOpen.HandleID, 0, []byte("parallel-bytes")); err != nil {
			t.Fatalf("Write() error = %v", err)
		}
		done := make(chan error, 8)
		for i := 0; i < 8; i++ {
			go func() {
				_, err := cli.Lookup(cli.RootNodeID, "shared.txt")
				done <- err
			}()
		}
		for i := 0; i < 8; i++ {
			if err := <-done; err != nil {
				t.Fatalf("Lookup while writer open: %v", err)
			}
		}
		readOpen, err := cli.OpenRead(lookup.Entry.NodeID)
		if err != nil {
			t.Fatalf("OpenRead(while write open) error = %v", err)
		}
		if _, err := cli.CloseHandle(readOpen.HandleID); err != nil {
			t.Fatalf("CloseHandle(read) error = %v", err)
		}
		if _, err := cli.Flush(writeOpen.HandleID); err != nil {
			t.Fatalf("Flush() error = %v", err)
		}
		if _, err := cli.CloseHandle(writeOpen.HandleID); err != nil {
			t.Fatalf("CloseHandle(write) error = %v", err)
		}
	})
}
