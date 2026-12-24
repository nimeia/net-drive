package server

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"
)

type ServerConfig struct {
	Addr                  string        `json:"addr"`
	RootPath              string        `json:"root_path"`
	AuthToken             string        `json:"auth_token,omitempty"`
	AuthTokenEnv          string        `json:"auth_token_env,omitempty"`
	JournalRetention      int           `json:"journal_retention"`
	StatusAddr            string        `json:"status_addr"`
	AuditLogPath          string        `json:"audit_log_path"`
	TLSCertFile           string        `json:"tls_cert_file,omitempty"`
	TLSKeyFile            string        `json:"tls_key_file,omitempty"`
	WatchEnabled          *bool         `json:"watch_enabled,omitempty"`
	WatchIntervalMillis   int           `json:"watch_interval_ms,omitempty"`
	WatchMaxEntries       int           `json:"watch_max_entries,omitempty"`
	MaxConnections        int           `json:"max_connections,omitempty"`
	AccessTokens          []AccessToken `json:"access_tokens,omitempty"`
	TokenTTLSeconds       int           `json:"token_ttl_seconds,omitempty"`
	TokenHMACSecret       string        `json:"token_hmac_secret,omitempty"`
	SsoHMACSecret         string        `json:"sso_hmac_secret,omitempty"`
	RequireExchangedToken bool          `json:"require_exchanged_token,omitempty"`
	TLSClientCAFile       string        `json:"tls_client_ca_file,omitempty"`
	ExtraIgnoreDirs       []string      `json:"extra_ignore_dirs,omitempty"`
}

func LoadServerConfig(path string) (ServerConfig, error) {
	var cfg ServerConfig
	file, err := os.Open(path)
	if err != nil {
		return cfg, err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return cfg, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return cfg, fmt.Errorf("server config must contain exactly one JSON object")
		}
		return cfg, fmt.Errorf("decode trailing server config data: %w", err)
	}
	return cfg, nil
}

func (c ServerConfig) ApplyToServer(s *Server) error {
	if c.AuthToken != "" && c.AuthTokenEnv != "" {
		return fmt.Errorf("auth_token and auth_token_env are mutually exclusive")
	}
	if (c.TLSCertFile == "") != (c.TLSKeyFile == "") {
		return fmt.Errorf("tls_cert_file and tls_key_file must be configured together")
	}
	if c.Addr != "" {
		s.Addr = c.Addr
	}
	if c.RootPath != "" {
		s.RootPath = c.RootPath
	}
	if c.AuthToken != "" {
		s.AuthToken = c.AuthToken
	}
	if c.AuthTokenEnv != "" {
		token, ok := os.LookupEnv(c.AuthTokenEnv)
		if !ok || token == "" {
			return fmt.Errorf("authentication token environment variable %q is empty", c.AuthTokenEnv)
		}
		s.AuthToken = token
	}
	if c.JournalRetention > 0 {
		s.JournalRetention = c.JournalRetention
	}
	if c.WatchEnabled != nil {
		s.DisableWatch = !*c.WatchEnabled
	}
	if c.WatchIntervalMillis > 0 {
		s.WatchInterval = time.Duration(c.WatchIntervalMillis) * time.Millisecond
	}
	if c.WatchMaxEntries > 0 {
		s.WatchMaxEntries = c.WatchMaxEntries
	}
	if c.MaxConnections > 0 {
		s.MaxConnections = c.MaxConnections
	}
	if len(c.AccessTokens) > 0 {
		s.AccessTokens = append([]AccessToken(nil), c.AccessTokens...)
	}
	if c.TokenTTLSeconds > 0 {
		s.TokenTTL = time.Duration(c.TokenTTLSeconds) * time.Second
	}
	if c.TokenHMACSecret != "" {
		s.TokenHMACKey = []byte(c.TokenHMACSecret)
	}
	if c.SsoHMACSecret != "" {
		s.SsoHMACKey = []byte(c.SsoHMACSecret)
	}
	s.RequireExchangedToken = c.RequireExchangedToken
	if len(c.ExtraIgnoreDirs) > 0 {
		s.ExtraIgnoreDirs = append([]string(nil), c.ExtraIgnoreDirs...)
	}
	if c.TLSCertFile != "" {
		tlsConfig, err := LoadServerTLSConfig(c.TLSCertFile, c.TLSKeyFile)
		if err != nil {
			return err
		}
		s.TLSConfig = tlsConfig
	}
	if c.TLSClientCAFile != "" {
		if s.TLSConfig == nil {
			return fmt.Errorf("tls_client_ca_file requires tls_cert_file and tls_key_file")
		}
		if err := applyClientCA(s.TLSConfig, c.TLSClientCAFile); err != nil {
			return err
		}
	}
	if c.AuditLogPath != "" {
		audit, err := NewAuditLogger(c.AuditLogPath)
		if err != nil {
			return err
		}
		s.Audit = audit
	}
	return nil
}

func LoadServerTLSConfig(certFile, keyFile string) (*tls.Config, error) {
	certificate, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("load TLS certificate: %w", err)
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{certificate},
	}, nil
}

func applyClientCA(cfg *tls.Config, caFile string) error {
	pem, err := os.ReadFile(caFile)
	if err != nil {
		return fmt.Errorf("read TLS client CA file: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return fmt.Errorf("tls_client_ca_file %q contains no certificates", caFile)
	}
	cfg.ClientCAs = pool
	cfg.ClientAuth = tls.VerifyClientCertIfGiven
	return nil
}

func (s *Server) ValidateConfiguration() error {
	if s.Addr == "" {
		return fmt.Errorf("listen address is required")
	}
	host, _, err := net.SplitHostPort(s.Addr)
	if err != nil {
		return fmt.Errorf("invalid listen address %q: %w", s.Addr, err)
	}
	if err := validateAuthToken(s.AuthToken); err != nil {
		return err
	}
	for i, tok := range s.AccessTokens {
		if err := validateAuthToken(tok.Token); err != nil {
			return fmt.Errorf("access_tokens[%d]: %w", i, err)
		}
	}
	if s.TokenTTL < 0 || s.TokenTTL > maxTokenTTL {
		return fmt.Errorf("token ttl must be between 0 and 24h")
	}
	if len(s.SsoHMACKey) > 0 && len(s.SsoHMACKey) < 16 {
		return fmt.Errorf("sso_hmac_secret must be at least 16 bytes")
	}
	if len(s.TokenHMACKey) > 0 && len(s.TokenHMACKey) < 16 {
		return fmt.Errorf("token_hmac_secret must be at least 16 bytes")
	}
	if !isLoopbackHost(host) && s.TLSConfig == nil {
		return fmt.Errorf("TLS is required when listening on non-loopback address %q", s.Addr)
	}
	if s.TLSConfig != nil {
		if s.TLSConfig.MinVersion < tls.VersionTLS12 {
			return fmt.Errorf("TLS minimum version must be TLS 1.2 or newer")
		}
		if len(s.TLSConfig.Certificates) == 0 && s.TLSConfig.GetCertificate == nil && s.TLSConfig.GetConfigForClient == nil {
			return fmt.Errorf("TLS server certificate is required")
		}
	}
	if s.JournalRetention <= 0 || s.JournalRetention > 1_000_000 {
		return fmt.Errorf("journal retention must be between 1 and 1000000")
	}
	if s.WatchInterval < 100*time.Millisecond || s.WatchInterval > time.Hour {
		return fmt.Errorf("watch interval must be between 100ms and 1h")
	}
	if s.WatchMaxEntries <= 0 || s.WatchMaxEntries > 1_000_000 {
		return fmt.Errorf("watch max entries must be between 1 and 1000000")
	}
	if s.MaxConnections <= 0 || s.MaxConnections > 100_000 {
		return fmt.Errorf("max connections must be between 1 and 100000")
	}
	root, err := filepath.Abs(s.RootPath)
	if err != nil {
		return fmt.Errorf("resolve root path: %w", err)
	}
	info, err := os.Stat(root)
	if err != nil {
		return fmt.Errorf("stat root path: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("root path must be a directory")
	}
	return nil
}

func validateAuthToken(token string) error {
	if len(token) < 16 || len(token) > 4096 {
		return fmt.Errorf("authentication token must be between 16 and 4096 bytes")
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if host == "" || host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func ValidateStatusAddress(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid status address %q: %w", addr, err)
	}
	if !isLoopbackHost(host) {
		return fmt.Errorf("status endpoint must listen on a loopback address")
	}
	return nil
}
