package desktop

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"developer-mount/internal/schedule"
	"developer-mount/internal/server"
)

func TestScheduledMountKeepsTLSServerName(t *testing.T) {
	const (
		mountToken      = "integration-test-token"
		relayCredential = "relay-registration-credential"
		workspaceID     = "lab-workspace"
		certName        = "files.example"
	)
	certFile, keyFile := writeServerCertificate(t, certName)
	serverTLS, err := server.LoadServerTLSConfig(certFile, keyFile)
	if err != nil {
		t.Fatalf("LoadServerTLSConfig() error = %v", err)
	}
	serverLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	t.Cleanup(func() { _ = serverLn.Close() })
	srv := server.New(serverLn.Addr().String())
	srv.RootPath = t.TempDir()
	srv.AuthToken = mountToken
	srv.DisableWatch = true
	go func() { _ = srv.Serve(tls.NewListener(serverLn, serverTLS)) }()

	schedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	t.Cleanup(func() { _ = schedLn.Close() })
	go func() { _ = schedule.NewService().Serve(schedLn) }()

	registration, err := schedule.ServeWorkspace(t.Context(), schedule.JoinConfig{
		SchedAddr:   schedLn.Addr().String(),
		WorkspaceID: workspaceID,
		Credential:  relayCredential,
		BridgeAddr:  serverLn.Addr().String(),
	})
	if err != nil {
		t.Fatalf("ServeWorkspace() error = %v", err)
	}
	t.Cleanup(func() { _ = registration.Close() })

	cases := []struct {
		name    string
		address string
		server  string
	}{
		{name: "address host", address: certName + ":17890", server: ""},
		{name: "explicit name", address: "203.0.113.8:17890", server: certName},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertScheduledTLSMount(t, WorkspaceConfig{
				Name:            "devmount",
				Address:         tc.address,
				Workspace:       "/workspace",
				Token:           mountToken,
				TLS:             true,
				TLSCA:           certFile,
				TLSServerName:   tc.server,
				Drive:           "V",
				ScheduleAddr:    schedLn.Addr().String(),
				WorkspaceID:     workspaceID,
				RelayCredential: relayCredential,
			}, certName, certFile)
		})
	}
}

func assertScheduledTLSMount(t *testing.T, config WorkspaceConfig, wantName, certFile string) {
	t.Helper()
	argsFile := filepath.Join(t.TempDir(), "mount-args.txt")
	previousWinFsp := lookupWinFsp
	previousDrive := lookupDriveFree
	previousMount := lookupMountPoint
	lookupWinFsp = func() string { return `C:\WinFsp` }
	lookupDriveFree = func(string) bool { return true }
	lookupMountPoint = func(string) bool {
		_, statErr := os.Stat(argsFile)
		return statErr == nil
	}
	t.Cleanup(func() {
		lookupWinFsp = previousWinFsp
		lookupDriveFree = previousDrive
		lookupMountPoint = previousMount
	})

	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("Executable() error = %v", err)
	}
	manager := NewManager(executable)
	manager.extraEnv = []string{
		"DEVMOUNT_STUB_MOUNT=1",
		"DEVMOUNT_ARGS_FILE=" + argsFile,
	}
	t.Cleanup(func() { _, _ = manager.Unmount() })

	result, err := manager.Check(config)
	if err != nil {
		t.Fatalf("Check() result=%+v error=%v", result, err)
	}
	if !result.OK || !result.Authenticated || !result.WorkspaceReady {
		t.Fatalf("Check() result=%+v", result)
	}
	if result.ServerName != "devmount-server" {
		t.Fatalf("Check() server name = %q", result.ServerName)
	}
	if result.TLSVersion != "TLS 1.2" && result.TLSVersion != "TLS 1.3" {
		t.Fatalf("Check() TLS version = %q", result.TLSVersion)
	}

	status, err := manager.Mount(config)
	if err != nil {
		t.Fatalf("Mount() status=%+v error=%v", status, err)
	}
	data, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	t.Logf("mount arguments:\n%s", data)
	args := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if got := flagValue(args, "-tls-server-name"); got != wantName {
		t.Fatalf("-tls-server-name = %q, want %q\n%s", got, wantName, data)
	}
	if got := flagValue(args, "-tls-ca"); got != certFile {
		t.Fatalf("-tls-ca = %q, want %q\n%s", got, certFile, data)
	}
	if strings.Contains(string(data), "-tls-insecure-skip-verify") {
		t.Fatalf("mount arguments skip certificate verification:\n%s", data)
	}
	dialAddr := flagValue(args, "-addr")
	host, port, err := net.SplitHostPort(dialAddr)
	if err != nil {
		t.Fatalf("mounted -addr %q is not host:port: %v\n%s", dialAddr, err, data)
	}
	if host != "127.0.0.1" || port == "" {
		t.Fatalf("-addr = %q, want a local host:port endpoint", dialAddr)
	}
	if dialAddr == config.Address || strings.Contains(string(data), config.RelayCredential) || strings.Contains(string(data), config.WorkspaceID) {
		t.Fatalf("mount arguments expose the workspace address or scheduling identity:\n%s", data)
	}
}

func flagValue(args []string, name string) string {
	for i := 0; i < len(args)-1; i++ {
		if args[i] == name {
			return args[i+1]
		}
	}
	return ""
}

func writeServerCertificate(t *testing.T, dnsName string) (certFile, keyFile string) {
	t.Helper()
	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error = %v", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		t.Fatalf("certificate serial error = %v", err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: dnsName},
		DNSNames:     []string{dnsName},
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:         true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &privateKey.PublicKey, privateKey)
	if err != nil {
		t.Fatalf("CreateCertificate() error = %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(privateKey)
	if err != nil {
		t.Fatalf("MarshalECPrivateKey() error = %v", err)
	}
	dir := t.TempDir()
	certFile = filepath.Join(dir, "server.crt")
	keyFile = filepath.Join(dir, "server.key")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatalf("write certificate error = %v", err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatalf("write private key error = %v", err)
	}
	return certFile, keyFile
}
