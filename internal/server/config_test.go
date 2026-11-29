package server

import (
	"crypto/tls"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadServerConfig(t *testing.T) {
	t.Run("valid-json", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "devmount.json")
		if err := os.WriteFile(path, []byte(`{"addr":"127.0.0.1:1234","root_path":"/tmp/workspace","auth_token":"secret","journal_retention":99,"status_addr":"127.0.0.1:8080","audit_log_path":"audit.jsonl"}`), 0o644); err != nil {
			t.Fatalf("WriteFile(config) error = %v", err)
		}
		cfg, err := LoadServerConfig(path)
		if err != nil {
			t.Fatalf("LoadServerConfig() error = %v", err)
		}
		if cfg.Addr != "127.0.0.1:1234" || cfg.RootPath != "/tmp/workspace" || cfg.AuthToken != "secret" || cfg.JournalRetention != 99 || cfg.StatusAddr != "127.0.0.1:8080" || cfg.AuditLogPath != "audit.jsonl" {
			t.Fatalf("LoadServerConfig() = %+v", cfg)
		}
	})

	t.Run("invalid-json", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "broken.json")
		if err := os.WriteFile(path, []byte(`{"addr":`), 0o644); err != nil {
			t.Fatalf("WriteFile(config) error = %v", err)
		}
		if _, err := LoadServerConfig(path); err == nil {
			t.Fatalf("LoadServerConfig() error = nil, want invalid json error")
		}
	})

	t.Run("unknown-and-trailing-fields", func(t *testing.T) {
		for _, body := range []string{
			`{"addr":"127.0.0.1:1","unknown":true}`,
			`{"addr":"127.0.0.1:1"} {"root_path":"."}`,
		} {
			path := filepath.Join(t.TempDir(), "invalid.json")
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadServerConfig(path); err == nil {
				t.Fatalf("LoadServerConfig(%q) error = nil", body)
			}
		}
	})
}

func TestServerConfigEnvironmentAndValidation(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DEVMOUNT_TEST_TOKEN", "environment-secret")
	enabled := false
	s := New("127.0.0.1:17890")
	cfg := ServerConfig{
		RootPath:            root,
		AuthTokenEnv:        "DEVMOUNT_TEST_TOKEN",
		WatchEnabled:        &enabled,
		WatchIntervalMillis: 500,
		WatchMaxEntries:     1234,
		MaxConnections:      42,
	}
	if err := cfg.ApplyToServer(s); err != nil {
		t.Fatal(err)
	}
	if s.AuthToken != "environment-secret" || !s.DisableWatch || s.WatchInterval != 500*time.Millisecond || s.WatchMaxEntries != 1234 || s.MaxConnections != 42 {
		t.Fatalf("server config = %+v", s)
	}
	if err := s.ValidateConfiguration(); err != nil {
		t.Fatalf("ValidateConfiguration() error = %v", err)
	}

	s.Addr = "0.0.0.0:17890"
	if err := s.ValidateConfiguration(); err == nil {
		t.Fatal("non-loopback plaintext configuration unexpectedly passed")
	}
	s.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{{Certificate: [][]byte{{1}}}}}
	if err := s.ValidateConfiguration(); err != nil {
		t.Fatalf("TLS non-loopback configuration error = %v", err)
	}
	if err := ValidateStatusAddress("0.0.0.0:17891"); err == nil {
		t.Fatal("non-loopback status address unexpectedly passed")
	}
}

func TestServerConnectionLimitAccounting(t *testing.T) {
	s := New("127.0.0.1:17890")
	s.MaxConnections = 1
	if !s.tryAcquireConnection() {
		t.Fatal("first connection slot was rejected")
	}
	if s.tryAcquireConnection() {
		t.Fatal("second connection slot was accepted above limit")
	}
	s.activeConns.Add(-1)
	if !s.tryAcquireConnection() {
		t.Fatal("released connection slot was not reusable")
	}
	s.activeConns.Add(-1)
}

func TestServerConfigRejectsConflictingSecretsAndIncompleteTLS(t *testing.T) {
	s := New("127.0.0.1:17890")
	if err := (ServerConfig{AuthToken: "one", AuthTokenEnv: "TOKEN"}).ApplyToServer(s); err == nil {
		t.Fatal("conflicting authentication sources unexpectedly passed")
	}
	if err := (ServerConfig{TLSCertFile: "cert.pem"}).ApplyToServer(s); err == nil {
		t.Fatal("incomplete TLS configuration unexpectedly passed")
	}
}

func TestServerConfigurationRejectsWeakSecretsAndInvalidTLS(t *testing.T) {
	s := New("127.0.0.1:17890")
	s.RootPath = t.TempDir()
	s.AuthToken = "too-short"
	if err := s.ValidateConfiguration(); err == nil {
		t.Fatal("short authentication token unexpectedly passed")
	}
	s.AuthToken = "sufficiently-long-test-token"
	s.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS11, Certificates: []tls.Certificate{{Certificate: [][]byte{{1}}}}}
	if err := s.ValidateConfiguration(); err == nil {
		t.Fatal("TLS 1.1 configuration unexpectedly passed")
	}
	s.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	if err := s.ValidateConfiguration(); err == nil {
		t.Fatal("TLS configuration without a certificate unexpectedly passed")
	}
}

func TestServerConfigApplyToServer(t *testing.T) {
	root := t.TempDir()
	auditPath := filepath.Join(t.TempDir(), "audit.jsonl")
	s := New("127.0.0.1:1111")
	s.RootPath = "/old/root"
	s.AuthToken = "old-token"
	s.JournalRetention = 10

	cfg := ServerConfig{
		Addr:             "127.0.0.1:2222",
		RootPath:         root,
		AuthToken:        "new-token",
		JournalRetention: 64,
		AuditLogPath:     auditPath,
	}
	if err := cfg.ApplyToServer(s); err != nil {
		t.Fatalf("ApplyToServer() error = %v", err)
	}
	defer s.Audit.Close()

	if s.Addr != cfg.Addr || s.RootPath != cfg.RootPath || s.AuthToken != cfg.AuthToken || s.JournalRetention != cfg.JournalRetention {
		t.Fatalf("server after ApplyToServer() = %+v", s)
	}
	if s.Audit == nil {
		t.Fatalf("expected audit logger to be created")
	}
	if err := s.Audit.Log(AuditRecord{Category: "test", Action: "apply-config", Outcome: "success"}); err != nil {
		t.Fatalf("Audit.Log() error = %v", err)
	}
	if data, err := os.ReadFile(auditPath); err != nil {
		t.Fatalf("ReadFile(audit) error = %v", err)
	} else if len(data) == 0 {
		t.Fatalf("audit log file is empty")
	}
}
