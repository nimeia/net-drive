//go:build windows

package winfsp

import (
	"testing"

	"developer-mount/internal/mountcore"
	"developer-mount/internal/protocol"
	"developer-mount/internal/winfsp/adapter"
	"github.com/winfsp/cgofuse/fuse"
)

func fuseDirectoryFixture(count int) (*fuseFileSystem, *pagedDirectoryClient, *mountcore.Mount) {
	client := &pagedDirectoryClient{entries: make([]protocol.DirEntry, count)}
	for i, name := range namesFor(count) {
		client.entries[i] = protocol.DirEntry{NodeID: uint64(10 + i), Name: name, FileType: protocol.FileTypeFile}
	}
	m := mountcore.New(client, mountcore.Options{})
	return newFuseFileSystem(NewCallbacks(adapter.New(m))), client, m
}

// Exercise the default Windows backend with a buffer smaller than one RPC page.
func enumerateFuseDirectory(tb testing.TB, fs *fuseFileSystem, client *pagedDirectoryClient, capacity int) {
	tb.Helper()
	status, handle := fs.Opendir("/dir")
	if status != 0 {
		tb.Fatal(status)
	}
	defer fs.Releasedir("/dir", handle)
	var offset int64
	for {
		remaining := capacity
		status = fs.Readdir("/dir", func(name string, _ *fuse.Stat_t, next int64) bool {
			if remaining == 0 {
				return false
			}
			if next != offset+1 {
				tb.Fatalf("offset jumped from %d to %d", offset, next)
			}
			if next > 2 && name != client.entries[next-3].Name {
				tb.Fatalf("unexpected entry %s at %d", name, next)
			}
			offset = next
			remaining--
			return true
		}, offset, handle)
		if status != 0 {
			tb.Fatal(status)
		}
		if remaining != 0 {
			break
		}
	}
	if int(offset) != len(client.entries)+2 {
		tb.Fatalf("unexpected final offset %d", offset)
	}
}

func TestFuseDirectoryContinuation(t *testing.T) {
	for _, capacity := range []int{1, 2, 127, 256, 258, 1024} {
		fs, client, _ := fuseDirectoryFixture(518)
		enumerateFuseDirectory(t, fs, client, capacity)
		if client.reads != 3 {
			t.Fatalf("capacity %d required %d RPCs for three pages", capacity, client.reads)
		}
	}
}

func TestFuseDirectorySeekAndInvalidation(t *testing.T) {
	fs, client, m := fuseDirectoryFixture(600)
	status, handle := fs.Opendir("/dir")
	if status != 0 {
		t.Fatal(status)
	}
	defer fs.Releasedir("/dir", handle)
	check := func(index, calls int) {
		t.Helper()
		var first string
		status := fs.Readdir("/dir", func(name string, _ *fuse.Stat_t, off int64) bool {
			if first != "" {
				return false
			}
			first = name
			return true
		}, int64(index)+2, handle)
		if status != 0 || first != client.entries[index].Name || calls != client.reads {
			t.Fatalf("index %d yielded %q, status %d, calls %d want %d", index, first, status, client.reads, calls)
		}
	}
	check(0, 1)
	check(1, 1)
	check(410, 2)
	check(8, 3)
	m.InvalidateAll()
	check(9, 4)
	check(10, 4)
}

func BenchmarkFuseDirectoryContinuation(b *testing.B) {
	fs, client, _ := fuseDirectoryFixture(4096)
	for b.Loop() {
		enumerateFuseDirectory(b, fs, client, 127)
	}
	b.ReportMetric(float64(client.reads)/float64(b.N), "ReadDir/op")
}
