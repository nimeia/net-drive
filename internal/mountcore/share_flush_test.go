package mountcore

import (
	"sync"
	"testing"
	"time"
)

func TestFlushThenGetAttrSeesNewSizeAndModTime(t *testing.T) {
	client := newFakeClient()
	mount := New(client, Options{RootNodeID: 1, PathCacheTTL: time.Hour})
	saveStarted := time.Now()
	handle, err := mount.OpenWrite("/README.md", false)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("saved-editor-bytes")
	if _, err := mount.Write(handle.HandleID, 0, payload); err != nil {
		t.Fatal(err)
	}
	if err := mount.Flush(handle.HandleID); err != nil {
		t.Fatal(err)
	}

	info, err := mount.GetAttr("/README.md")
	if err != nil {
		t.Fatal(err)
	}
	if info.Size != int64(len(payload)) {
		t.Fatalf("GetAttr size = %d, want %d", info.Size, len(payload))
	}
	assertModTime(t, info.ModTime, saveStarted)

	handleInfo, err := mount.GetHandleInfo(handle.HandleID)
	if err != nil {
		t.Fatal(err)
	}
	if handleInfo.Size != info.Size || handleInfo.ModTime != info.ModTime {
		t.Fatalf("GetHandleInfo = %+v, want size/mtime from GetAttr %+v", handleInfo, info)
	}
}

func TestShareReadWriteDeleteWhileWriterOpen(t *testing.T) {
	client := newFakeClient()
	mount := New(client, Options{RootNodeID: 1})
	writer, err := mount.OpenWrite("/README.md", false)
	if err != nil {
		t.Fatal(err)
	}
	if writer.Share&ShareAll != ShareAll {
		t.Fatalf("OpenWrite share = %d, want ShareAll", writer.Share)
	}
	if _, err := mount.Write(writer.HandleID, 0, []byte("in-progress")); err != nil {
		t.Fatal(err)
	}

	reader, err := mount.Open("/README.md")
	if err != nil {
		t.Fatalf("Open(read) while writer open: %v", err)
	}
	if reader.Share&ShareRead == 0 {
		t.Fatalf("Open(read) share = %d, want ShareRead", reader.Share)
	}
	if _, err := mount.GetAttr("/README.md"); err != nil {
		t.Fatalf("GetAttr while writer open: %v", err)
	}
	if _, err := mount.Rename("/src/main.go", "/src/main.go.bak", false); err != nil {
		t.Fatalf("Rename while unrelated writer open: %v", err)
	}
	if err := mount.Close(reader.HandleID); err != nil {
		t.Fatal(err)
	}
	if err := mount.Flush(writer.HandleID); err != nil {
		t.Fatal(err)
	}
	if err := mount.Close(writer.HandleID); err != nil {
		t.Fatal(err)
	}
}

func TestRenameReplaceDropsOldDirectoryName(t *testing.T) {
	client := newFakeClient()
	mount := New(client, Options{RootNodeID: 1})
	tmp, err := mount.Create("/saved.txt.tmp", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mount.Write(tmp.HandleID, 0, []byte("new-bytes")); err != nil {
		t.Fatal(err)
	}
	if err := mount.Flush(tmp.HandleID); err != nil {
		t.Fatal(err)
	}
	if err := mount.Close(tmp.HandleID); err != nil {
		t.Fatal(err)
	}
	if _, err := mount.Rename("/saved.txt.tmp", "/README.md", true); err != nil {
		t.Fatal(err)
	}

	if _, err := mount.Lookup("/saved.txt.tmp"); err == nil {
		t.Fatal("Lookup(temp) succeeded after replace")
	}
	info, err := mount.GetAttr("/README.md")
	if err != nil {
		t.Fatal(err)
	}
	if info.Size != int64(len("new-bytes")) {
		t.Fatalf("GetAttr(target) size = %d, want %d", info.Size, len("new-bytes"))
	}

	dir, err := mount.OpenDirectory("/")
	if err != nil {
		t.Fatal(err)
	}
	page, err := mount.ReadDirectory(dir.HandleID, 0, 32)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range page.Entries {
		if entry.Name == "saved.txt.tmp" {
			t.Fatalf("new directory listing still has temp name: %+v", page.Entries)
		}
	}
}

func TestParallelGetAttrDuringSave(t *testing.T) {
	client := newFakeClient()
	mount := New(client, Options{RootNodeID: 1})
	handle, err := mount.OpenWrite("/README.md", false)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("parallel-save-payload")
	if _, err := mount.Write(handle.HandleID, 0, payload); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			info, err := mount.GetAttr("/README.md")
			if err != nil {
				errCh <- err
				return
			}
			if info.Size != 0 && info.Size != int64(len(payload)) && info.Size != 9 {
				errCh <- errSize(info.Size)
			}
		}()
	}
	if err := mount.Flush(handle.HandleID); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("parallel GetAttr: %v", err)
		}
	}
	info, err := mount.GetAttr("/README.md")
	if err != nil {
		t.Fatal(err)
	}
	if info.Size != int64(len(payload)) {
		t.Fatalf("GetAttr after flush size = %d, want %d", info.Size, len(payload))
	}
}

func errSize(size int64) error {
	return sizeError{size: size}
}

type sizeError struct{ size int64 }

func (e sizeError) Error() string {
	return "getattr returned unexpected size"
}

func assertModTime(t *testing.T, modTime string, saveStarted time.Time) {
	t.Helper()
	if modTime == "" {
		t.Fatal("ModTime is empty after flush")
	}
	parsed, err := time.Parse(time.RFC3339Nano, modTime)
	if err != nil {
		parsed, err = time.Parse(time.RFC3339, modTime)
	}
	if err != nil {
		t.Fatalf("parse ModTime %q: %v", modTime, err)
	}
	if parsed.Before(saveStarted.UTC().Add(-2 * time.Second)) {
		t.Fatalf("ModTime %v older than save %v", parsed, saveStarted)
	}
}
