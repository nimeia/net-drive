//go:build windows

package winfsp

import (
	"fmt"
	"testing"

	"developer-mount/internal/mountcore"
	"developer-mount/internal/protocol"
	"developer-mount/internal/winfsp/adapter"
)

type pagedDirectoryClient struct {
	callbackFakeClient
	entries []protocol.DirEntry
	reads   int
}

func (c *pagedDirectoryClient) ReadDir(_ uint64, cookie uint64, maxEntries uint32) (protocol.ReadDirResp, error) {
	c.reads++
	end := min(int(cookie)+int(maxEntries), len(c.entries))
	return protocol.ReadDirResp{Entries: c.entries[cookie:end], NextCookie: uint64(end), EOF: end == len(c.entries)}, nil
}

func TestNativeDirectoryContinuation(t *testing.T) {
	client := &pagedDirectoryClient{entries: make([]protocol.DirEntry, 513)}
	for i := range client.entries {
		name := fmt.Sprintf("item-%05d", i)
		if i < 127 {
			name = fmt.Sprintf("Z-%05d", i)
		}
		client.entries[i] = protocol.DirEntry{Name: name, NodeID: uint64(i + 10), FileType: protocol.FileTypeFile}
	}
	callbacks := NewCallbacks(adapter.New(mountcore.New(client, mountcore.Options{})))
	if visible, err := rootDirectoryHasVisibleEntries(callbacks); err != nil || !visible || client.reads != 1 {
		t.Fatalf("root probe visible=%v reads=%d err=%v", visible, client.reads, err)
	}
	client.reads = 0
	h, status := callbacks.OpenDirectory("/dir")
	if status != StatusSuccess {
		t.Fatal(status)
	}
	count, marker := 0, ""
	for {
		start := count
		eof, status := readDirectoryAfter(callbacks, h.HandleID, marker, func(info FileInfo) bool {
			if count-start == 127 {
				return false
			}
			if count >= len(client.entries) || info.Name != client.entries[count].Name {
				t.Fatalf("entry %d = %q", count, info.Name)
			}
			marker = info.Name
			count++
			return true
		})
		if status != StatusSuccess || count == start {
			t.Fatalf("stalled at %d with status %v", count, status)
		}
		if eof {
			break
		}
	}
	if count != len(client.entries) || client.reads != 3 {
		t.Fatalf("entries=%d, reads=%d", count, client.reads)
	}
	if status := callbacks.Close(h.HandleID); status != StatusSuccess {
		t.Fatal(status)
	}
	if _, status := readDirectoryAfter(callbacks, h.HandleID, marker, nil); status != StatusInvalidHandle {
		t.Fatalf("reading closed directory returned %v", status)
	}
}

func BenchmarkNativeDirectoryContinuation(b *testing.B) {
	client := &pagedDirectoryClient{entries: make([]protocol.DirEntry, 4096)}
	for i := range client.entries {
		client.entries[i] = protocol.DirEntry{Name: fmt.Sprintf("item-%05d.txt", i), NodeID: uint64(10 + i), FileType: protocol.FileTypeFile}
	}
	callbacks := NewCallbacks(adapter.New(mountcore.New(client, mountcore.Options{})))
	for b.Loop() {
		handle, status := callbacks.OpenDirectory("/dir")
		if status != StatusSuccess {
			b.Fatal(status)
		}
		count, marker := 0, ""
		for {
			remaining := 127
			eof, status := readDirectoryAfter(callbacks, handle.HandleID, marker, func(entry FileInfo) bool {
				if remaining == 0 {
					return false
				}
				count++
				remaining--
				marker = entry.Name
				return true
			})
			if status != StatusSuccess {
				b.Fatal(status)
			}
			if eof {
				break
			}
		}
		if count != len(client.entries) {
			b.Fatalf("got %d entries", count)
		}
		if status := callbacks.Close(handle.HandleID); status != StatusSuccess {
			b.Fatal(status)
		}
	}
	b.ReportMetric(float64(client.reads)/float64(b.N), "ReadDir/op")
}
