package mountcore

import (
	"fmt"
	"path/filepath"
	"testing"

	"developer-mount/internal/protocol"
)

type disconnectClient struct {
	*fakeClient
	down bool
}

func (d *disconnectClient) OpenRead(nodeID uint64) (protocol.OpenResp, error) {
	if d.down {
		return protocol.OpenResp{}, fmt.Errorf("disconnected")
	}
	return d.fakeClient.OpenRead(nodeID)
}

func (d *disconnectClient) GetAttr(nodeID uint64) (protocol.GetAttrResp, error) {
	if d.down {
		return protocol.GetAttrResp{}, fmt.Errorf("disconnected")
	}
	return d.fakeClient.GetAttr(nodeID)
}

func (d *disconnectClient) Lookup(parentNodeID uint64, name string) (protocol.LookupResp, error) {
	if d.down {
		return protocol.LookupResp{}, fmt.Errorf("disconnected")
	}
	return d.fakeClient.Lookup(parentNodeID, name)
}

func (d *disconnectClient) OpenWrite(nodeID uint64, truncate bool) (protocol.OpenResp, error) {
	if d.down {
		return protocol.OpenResp{}, fmt.Errorf("disconnected")
	}
	return d.fakeClient.OpenWrite(nodeID, truncate)
}

func TestPinnedOpenFileReadableDuringDisconnect(t *testing.T) {
	inner := newFakeClient()
	client := &disconnectClient{fakeClient: inner}
	dir := t.TempDir()
	mount := New(client, Options{RootNodeID: 1, WritebackDir: filepath.Join(dir, "wb")})
	defer mount.Stop()

	opened, err := mount.Open("/README.md")
	if err != nil {
		t.Fatalf("Open(README) error = %v", err)
	}
	if err := mount.Close(opened.HandleID); err != nil {
		t.Fatalf("Close error = %v", err)
	}

	client.down = true
	again, err := mount.Open("/README.md")
	if err != nil {
		t.Fatalf("Open after disconnect error = %v", err)
	}
	read, err := mount.Read(again.HandleID, 0, 32)
	if err != nil {
		t.Fatalf("Read after disconnect error = %v", err)
	}
	if string(read.Data) != "readme.md" {
		t.Fatalf("local-first read = %q", read.Data)
	}
	_ = mount.Close(again.HandleID)

	if _, err := mount.GetAttr("/src/main.go"); err == nil {
		t.Fatal("unopened file remained available while disconnected")
	}
}

func TestPinnedOpenFileWritableDuringDisconnect(t *testing.T) {
	inner := newFakeClient()
	client := &disconnectClient{fakeClient: inner}
	dir := t.TempDir()
	mount := New(client, Options{RootNodeID: 1, WritebackDir: filepath.Join(dir, "wb")})
	defer mount.Stop()

	opened, err := mount.Open("/README.md")
	if err != nil {
		t.Fatalf("Open(README) error = %v", err)
	}
	if err := mount.Close(opened.HandleID); err != nil {
		t.Fatalf("Close error = %v", err)
	}

	client.down = true
	again, err := mount.OpenWrite("/README.md", false)
	if err != nil {
		t.Fatalf("OpenWrite after disconnect error = %v", err)
	}
	written, err := mount.Write(again.HandleID, 0, []byte("offline-edit"))
	if err != nil {
		t.Fatalf("Write after disconnect error = %v", err)
	}
	if written.BytesWritten != len("offline-edit") {
		t.Fatalf("Write bytes = %d, want %d", written.BytesWritten, len("offline-edit"))
	}
	read, err := mount.Read(again.HandleID, 0, 32)
	if err != nil {
		t.Fatalf("Read after disconnect write error = %v", err)
	}
	if string(read.Data) != "offline-edit" {
		t.Fatalf("local-first write readback = %q", read.Data)
	}
	_ = mount.Close(again.HandleID)

	if _, err := mount.OpenWrite("/src/main.go", false); err == nil {
		t.Fatal("unopened file remained writable while disconnected")
	}
}
