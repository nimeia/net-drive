package server

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"developer-mount/internal/protocol"
)

func BenchmarkGitStatusWalk1000(b *testing.B) {
	root := b.TempDir()
	src := filepath.Join(root, "src")
	if err := os.Mkdir(src, 0o755); err != nil {
		b.Fatal(err)
	}
	for i := 0; i < 1000; i++ {
		name := filepath.Join(src, fmt.Sprintf("f-%04d.go", i))
		if err := os.WriteFile(name, []byte("package main\n"), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	backend, err := newMetadataBackend(root)
	if err != nil {
		b.Fatal(err)
	}
	srcInfo, err := backend.Lookup(backend.RootNodeID(), "src")
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cursor, err := backend.OpenDir(srcInfo.NodeID)
		if err != nil {
			b.Fatal(err)
		}
		for {
			page, err := backend.ReadDir(cursor, 0, 256)
			if err != nil {
				b.Fatal(err)
			}
			for _, entry := range page.Entries {
				if _, err := backend.GetAttr(entry.NodeID); err != nil {
					b.Fatal(err)
				}
			}
			if page.EOF {
				break
			}
		}
		_ = backend.CloseDir(cursor)
	}
}

func BenchmarkWatchPollWait(b *testing.B) {
	root := b.TempDir()
	backend, err := newMetadataBackend(root)
	if err != nil {
		b.Fatal(err)
	}
	j := newJournalBroker(backend, time.Now, 256)
	watchID, startSeq, err := j.Subscribe(backend.RootNodeID(), true)
	if err != nil {
		b.Fatal(err)
	}
	j.Append(protocol.WatchEvent{EventType: protocol.EventCreate, Path: "bench.txt"})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := j.PollWait(0, watchID, startSeq, 8, time.Millisecond); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEditorSaveFlush(b *testing.B) {
	root := b.TempDir()
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("seed"), 0o644); err != nil {
		b.Fatal(err)
	}
	backend, err := newMetadataBackend(root)
	if err != nil {
		b.Fatal(err)
	}
	lookup, err := backend.Lookup(backend.RootNodeID(), "notes.txt")
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	payload := []byte("saved-bytes")
	for i := 0; i < b.N; i++ {
		handle, _, err := backend.OpenFile(lookup.NodeID, true, false)
		if err != nil {
			b.Fatal(err)
		}
		if _, _, err := backend.WriteFile(handle, 0, payload); err != nil {
			b.Fatal(err)
		}
		if err := backend.FlushHandle(handle); err != nil {
			b.Fatal(err)
		}
		_ = backend.CloseHandle(handle)
	}
}
