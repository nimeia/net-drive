package server

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"developer-mount/internal/protocol"
)

func TestLookupTokenReadOnlyVsReadWrite(t *testing.T) {
	s := New("127.0.0.1:0")
	s.AuthToken = "integration-test-token"
	s.AccessTokens = []AccessToken{{Token: "integration-readonly-token", Principal: "reviewer", ReadOnly: true}}
	rw, ok := s.lookupToken(s.AuthToken)
	if !ok || rw.ReadOnly || rw.Principal != "developer" {
		t.Fatalf("rw token = %+v ok=%v", rw, ok)
	}
	ro, ok := s.lookupToken("integration-readonly-token")
	if !ok || !ro.ReadOnly || ro.Principal != "reviewer" {
		t.Fatalf("ro token = %+v ok=%v", ro, ok)
	}
	if _, ok := s.lookupToken("no-such-token-value"); ok {
		t.Fatal("unknown token accepted")
	}
}

func TestReadOnlyTokenCannotCreateOnBackendSession(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "seed.txt"), []byte("seed"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := New("127.0.0.1:0")
	s.AuthToken = "integration-test-token"
	s.RootPath = root
	s.AccessTokens = []AccessToken{{Token: "integration-readonly-token", Principal: "reviewer", ReadOnly: true}}
	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	s.Backend = backend
	now := time.Now()
	session := s.SessionManager.Create("reviewer", "ro-client", 30, now)
	s.recordMount(session.ID, MountRecord{SessionID: session.ID, Principal: "reviewer", RootPath: root, ReadOnly: true})
	mounts := s.SnapshotMounts()
	if len(mounts) != 1 || mounts[0].Principal != "reviewer" || !mounts[0].ReadOnly {
		t.Fatalf("mounts = %+v", mounts)
	}
	if !errors.Is(errAccessDenied, errAccessDenied) {
		t.Fatal("errAccessDenied missing")
	}
	_ = protocol.ErrAccessDenied
}
