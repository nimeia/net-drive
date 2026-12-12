package server

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestAtomicReplaceKeepsOriginalReadHandle(t *testing.T) {
	for _, ext := range []string{".txt", ".bin"} {
		t.Run(ext, func(t *testing.T) {
			root := t.TempDir()
			target := "note" + ext
			if err := os.WriteFile(filepath.Join(root, target), []byte("OLD"), 0644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "temp"), []byte("NEW FILE"), 0644); err != nil {
				t.Fatal(err)
			}
			b, err := newMetadataBackend(root)
			if err != nil {
				t.Fatal(err)
			}
			b.fileRoot, err = os.OpenRoot(b.resolvedRoot)
			if err != nil {
				t.Fatal(err)
			}
			defer b.fileRoot.Close()
			defer b.CloseAll()
			file, err := b.Lookup(1, target)
			if err != nil {
				t.Fatal(err)
			}
			rh, _, err := b.OpenFile(file.NodeID, false, false)
			if err != nil {
				t.Fatal(err)
			}
			old, _, err := b.ReadFile(rh, 0, 32)
			if err != nil {
				t.Fatal(err)
			}
			newFile, err := b.RenamePath(1, "temp", 1, target, true)
			if err != nil {
				t.Fatal(err)
			}
			now, _, err := b.ReadFile(rh, 0, 32)
			if err != nil {
				t.Fatal(err)
			}
			if string(old) != "OLD" || string(now) != "OLD" || newFile.NodeID == file.NodeID {
				t.Fatalf("original read %q then %q, node IDs %d and %d", old, now, file.NodeID, newFile.NodeID)
			}
			recovered, _, err := b.RecoverFileHandleForSession(0, rh, file.NodeID, false, false)
			if err != nil {
				t.Fatal(err)
			}
			data, _, err := b.ReadFile(recovered, 0, 32)
			if err != nil || string(data) != "OLD" {
				t.Fatalf("recovered read = %q, %v", data, err)
			}
			second, _, err := b.OpenFile(newFile.NodeID, false, false)
			if err != nil {
				t.Fatal(err)
			}
			data, _, err = b.ReadFile(second, 0, 32)
			if err != nil || string(data) != "NEW FILE" {
				t.Fatalf("replacement read = %q, %v", data, err)
			}
		})
	}
}

func TestExternalReplaceSurvivesOldDeleteOnClose(t *testing.T) {
	root := t.TempDir()
	b, err := newMetadataBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	defer b.CloseAll()
	_, id, err := b.CreateFile(1, "target.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.SetDeleteOnClose(id, true); err != nil {
		t.Fatal(err)
	}
	tmp, target := filepath.Join(root, "temp"), filepath.Join(root, "target.txt")
	if err := os.WriteFile(tmp, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Bypass the backend so the handle has not yet seen a watcher event.
	if err := renamePathOS(tmp, target, true); err != nil {
		t.Fatalf("rename(%q): %v", target, err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "new" {
		t.Fatalf("target immediately after replacement = %q, %v", data, err)
	}
	if deleted, err := b.closeHandleForSession(0, id); err != nil || deleted {
		t.Fatalf("closing old handle deleted=%t, err=%v", deleted, err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "new" {
		t.Fatalf("replacement after close = %q, %v", data, err)
	}
}

func TestChildNameConflictPreservesCaseChecks(t *testing.T) {
	if _, err := matchChildName([]string{"Foo.txt", "FOO.txt"}, "foo.txt"); err != errAccessDenied {
		t.Fatalf("ambiguous lookup error = %v", err)
	}
}

func TestFlushUsesCurrentNameAfterRename(t *testing.T) {
	root := t.TempDir()
	b, err := newMetadataBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	defer b.CloseAll()
	_, h, err := b.CreateFile(1, "temp.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.WriteFile(h, 0, []byte("data")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.RenamePath(1, "temp.txt", 1, "final.txt", true); err != nil {
		t.Fatal(err)
	}
	if err := b.FlushHandle(h); err != nil {
		t.Fatal(err)
	}
	info, err := b.Lookup(1, "final.txt")
	if err != nil {
		t.Fatal(err)
	}
	page, err := b.snapshotDir(1)
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "final.txt" || len(page) != 1 || page[0].Name != "final.txt" {
		t.Fatalf("lookup=%q page=%+v", info.Name, page)
	}
}

func TestLiveRecoveryPreservesDeleteOnCloseAndDirectorySnapshot(t *testing.T) {
	root := t.TempDir()
	b, err := newMetadataBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	defer b.CloseAll()
	entry, h, err := b.CreateFile(1, "before.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.SetDeleteOnClose(h, true); err != nil {
		t.Fatal(err)
	}
	dir, err := b.OpenDir(1)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.CreateFile(1, "after.txt", false); err != nil {
		t.Fatal(err)
	}
	newID, _, err := b.RecoverFileHandleForSession(0, h, entry.NodeID, true, true)
	if err != nil {
		t.Fatal(err)
	}
	again, _, err := b.RecoverFileHandleForSession(0, h, entry.NodeID, true, true)
	if err != nil || newID != again || h == newID {
		t.Fatalf("recovery IDs = %d, %d, %d, err=%v", h, newID, again, err)
	}
	name := filepath.Join(root, "before.txt")
	if _, err := os.Stat(name); err != nil {
		t.Fatalf("recovery closed the original handle: %v", err)
	}
	if err := b.CloseHandle(newID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(name); !os.IsNotExist(err) {
		t.Fatalf("delete on close: stat error = %v", err)
	}
	newDir, err := b.RecoverDirCursorForSession(0, dir, 1)
	if err != nil {
		t.Fatal(err)
	}
	page, err := b.ReadDir(newDir, 0, 10)
	if err != nil || len(page.Entries) != 1 || page.Entries[0].Name != "before.txt" {
		t.Fatalf("recovered directory = %+v, %v", page, err)
	}
	if err := b.CloseDir(newDir); err != nil {
		t.Fatal(err)
	}
	if len(b.recoveredCursors) != 0 || len(b.recoveredHandles) != 0 {
		t.Fatal("closed objects retained recovery keys")
	}
}

func TestRootContentPrefetchIsBounded(t *testing.T) {
	root := t.TempDir()
	for i := range maxRootPrefetchFiles + 1 {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("%d.txt", i)), []byte("a"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b, err := newMetadataBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	defer b.CloseAll()
	if n := b.Stats().SmallFilePrefetches; n > maxRootPrefetchFiles {
		t.Fatalf("read %d files during startup", n)
	}
}
