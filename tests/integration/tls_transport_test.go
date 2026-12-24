package integration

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
	"testing"
	"time"

	"developer-mount/internal/client"
	"developer-mount/internal/server"
)

func TestTLSTransportHandshakeAndAuthenticatedRequest(t *testing.T) {
	certFile, keyFile := writeTestCertificate(t)
	serverTLS, err := server.LoadServerTLSConfig(certFile, keyFile)
	if err != nil {
		t.Fatalf("LoadServerTLSConfig() error = %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}

	srv := server.New(ln.Addr().String())
	srv.RootPath = t.TempDir()
	srv.AuthToken = testAuthToken
	srv.DisableWatch = true
	tlsListener := tls.NewListener(ln, serverTLS)
	serveTestWorkspace(t, srv, tlsListener)

	clientTLS, err := client.LoadTLSConfig(certFile, "localhost", false)
	if err != nil {
		t.Fatalf("LoadTLSConfig() error = %v", err)
	}
	cli := client.New(ln.Addr().String())
	cli.TLSConfig = clientTLS
	if err := cli.Connect(); err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })

	if _, err := cli.Hello(); err != nil {
		t.Fatalf("Hello() over TLS error = %v", err)
	}
	if resp, err := cli.Auth(testAuthToken); err != nil || !resp.Authenticated {
		t.Fatalf("Auth() over TLS response=%+v error=%v", resp, err)
	}
	if resp, err := cli.CreateSession("tls-integration-client", 30); err != nil || resp.SessionID == 0 {
		t.Fatalf("CreateSession() over TLS response=%+v error=%v", resp, err)
	}
	if _, err := cli.GetAttr(cli.RootNodeID); err != nil {
		t.Fatalf("GetAttr() over TLS error = %v", err)
	}
}

func writeTestCertificate(t testing.TB) (certFile, keyFile string) {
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
		Subject:      pkix.Name{CommonName: "localhost"},
		DNSNames:     []string{"localhost"},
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

func writeMTLSCertificates(t testing.TB) (caFile, serverCert, serverKey, clientCert, clientKey string) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	serial := func() *big.Int {
		n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	caTemplate := &x509.Certificate{
		SerialNumber:          serial(),
		Subject:               pkix.Name{CommonName: "devmount-test-ca"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	serverKeyEC, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serverTemplate := &x509.Certificate{
		SerialNumber: serial(),
		Subject:      pkix.Name{CommonName: "localhost"},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	serverDER, err := x509.CreateCertificate(rand.Reader, serverTemplate, caTemplate, &serverKeyEC.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	clientKeyEC, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	clientTemplate := &x509.Certificate{
		SerialNumber: serial(),
		Subject:      pkix.Name{CommonName: "alice@corp"},
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	clientDER, err := x509.CreateCertificate(rand.Reader, clientTemplate, caTemplate, &clientKeyEC.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writePEM := func(name, pemType string, der []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: pemType, Bytes: der}), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	caFile = writePEM("ca.crt", "CERTIFICATE", caDER)
	serverCert = writePEM("server.crt", "CERTIFICATE", serverDER)
	serverKeyDER, err := x509.MarshalECPrivateKey(serverKeyEC)
	if err != nil {
		t.Fatal(err)
	}
	serverKey = writePEM("server.key", "EC PRIVATE KEY", serverKeyDER)
	clientCert = writePEM("client.crt", "CERTIFICATE", clientDER)
	clientKeyDER, err := x509.MarshalECPrivateKey(clientKeyEC)
	if err != nil {
		t.Fatal(err)
	}
	clientKey = writePEM("client.key", "EC PRIVATE KEY", clientKeyDER)
	return caFile, serverCert, serverKey, clientCert, clientKey
}
