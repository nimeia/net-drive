package clientcore

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadTLSConfig(t *testing.T) {
	config, err := LoadTLSConfig("", "server.example", false)
	if err != nil {
		t.Fatal(err)
	}
	if config.ServerName != "server.example" || config.InsecureSkipVerify {
		t.Fatalf("TLS config = %+v", config)
	}

	path := filepath.Join(t.TempDir(), "invalid.pem")
	if err := os.WriteFile(path, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTLSConfig(path, "", false); err == nil {
		t.Fatal("invalid CA bundle unexpectedly passed")
	}
}
