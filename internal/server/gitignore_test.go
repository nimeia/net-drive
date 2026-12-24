package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInferWorkspaceProfileReadsGitignoreWithoutOverridingHotDirs(t *testing.T) {
	root := t.TempDir()
	gitignore := "vendor/\ncoverage/\nsrc/\nnode_modules/\n"
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(gitignore), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	profile := inferWorkspaceProfile(root)
	if !profile.IsIgnoredDir("vendor") || !profile.IsIgnoredDir("coverage") {
		t.Fatalf("gitignore extras missing: %+v", profile.IgnoreDirs)
	}
	if !profile.IsHotDir("src") {
		t.Fatal("src should stay a hot dir")
	}
	if profile.IsIgnoredDir("src") {
		t.Fatal(".gitignore must not override forced hot dir src")
	}
	if !profile.IsIgnoredDir("node_modules") {
		t.Fatal("default ignore node_modules missing")
	}
}

func TestAddIgnoreDirsSkipsHotDirs(t *testing.T) {
	profile := defaultWorkspaceProfile()
	profile.AddIgnoreDirs([]string{"vendor", "src", "../oops", "ok-dir"})
	if !profile.IsIgnoredDir("vendor") || !profile.IsIgnoredDir("ok-dir") {
		t.Fatalf("extra ignores missing: %+v", profile.IgnoreDirs)
	}
	if profile.IsIgnoredDir("src") {
		t.Fatal("hot dir src must not become ignored")
	}
	if profile.IsIgnoredDir("oops") {
		t.Fatal("path traversal ignore accepted")
	}
}

func TestBackendExtraIgnoreAndGitHint(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".git", "refs", "heads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "refs", "heads", "main"), []byte("0123456789abcdef0123456789abcdef01234567\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	backend, err := newMetadataBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	backend.AddIgnoreDirs([]string{"vendor", "src"})
	if !backend.IsIgnoredDir("vendor") {
		t.Fatal("extra ignore vendor missing")
	}
	if backend.IsIgnoredDir("src") {
		t.Fatal("hot dir src ignored")
	}
	info := backend.ProfileInfo()
	foundVendor := false
	for _, name := range info.IgnoreDirs {
		if name == "vendor" {
			foundVendor = true
		}
		if name == "src" {
			t.Fatal("src listed as ignore")
		}
	}
	if !foundVendor {
		t.Fatalf("profile ignores = %v", info.IgnoreDirs)
	}
	hint := snapshotGit(root)
	if hint == nil || !hint.Present || hint.Branch != "main" || hint.Head != "0123456789abcdef0123456789abcdef01234567" {
		t.Fatalf("git hint = %+v", hint)
	}
}
