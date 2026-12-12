package server

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestRevalidateSiblingsBypassesStaleMetadataAndPreservesOrder(t *testing.T) {
	root := t.TempDir()
	b, err := newMetadataBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	ids := []uint64{1, 0, 999}
	for i := 0; i < 32; i++ {
		name := fmt.Sprintf("item%02d", i)
		if err := os.WriteFile(filepath.Join(root, name), []byte("old"), 0644); err != nil {
			t.Fatal(err)
		}
		info, err := b.Lookup(1, name)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, info.NodeID)
	}
	ids = append(ids, ids[3])
	if err := os.WriteFile(filepath.Join(root, "item00"), []byte("updated"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "item01")); err != nil {
		t.Fatal(err)
	}
	out := b.revalidateNodes(ids)
	for i, id := range ids {
		shouldExist := i != 1 && i != 2 && i != 4
		if out[i].NodeID != id || out[i].Exists != shouldExist || out[i].Error != "" {
			t.Fatalf("entry %d: %+v", i, out[i])
		}
	}
	if out[3].Entry.Size != 7 || out[3] != out[len(out)-1] {
		t.Fatalf("changed and duplicate entries: %+v %+v", out[3], out[len(out)-1])
	}
	if _, err := b.nodeByID(ids[4]); !os.IsNotExist(err) {
		t.Fatalf("stale mapping: %v", err)
	}
	if err := os.Remove(filepath.Join(root, "item00")); err != nil {
		t.Fatal(err)
	}
	if entry, err := b.RevalidateNode(ids[3]); err != nil || entry.Exists {
		t.Fatalf("single missing node %+v %v", entry, err)
	}
}

func TestRevalidateDoesNotPublishObsoleteDirectoryEntry(t *testing.T) {
	root := t.TempDir()
	name := "before.txt"
	if err := os.WriteFile(filepath.Join(root, name), []byte("test"), 0644); err != nil {
		t.Fatal(err)
	}
	b, err := newMetadataBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := b.Lookup(1, name)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := b.nodeByID(entry.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	stat, err := os.Stat(filepath.Join(root, name))
	if err != nil {
		t.Fatal(err)
	}
	generation := b.cacheGeneration.Load()
	if _, err := b.RenamePath(1, name, 1, "after.txt", false); err != nil {
		t.Fatal(err)
	}
	old, err := b.revalidateRecord(rec, stat, generation)
	if err != nil || old.Exists {
		t.Fatalf("obsolete record: %+v %v", old, err)
	}
	current, err := b.RevalidateNode(entry.NodeID)
	if err != nil || !current.Exists || current.Entry.Name != "after.txt" {
		t.Fatalf("renamed: %+v %v", current, err)
	}
}
