package integration

import (
	"crypto/tls"
	"crypto/x509"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"developer-mount/internal/client"
	"developer-mount/internal/protocol"
	"developer-mount/internal/server"
)

func TestTokenExchangeBootstrapAndRequireExchanged(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := server.New(ln.Addr().String())
	srv.AuthToken = testAuthToken
	srv.RootPath = t.TempDir()
	srv.DisableWatch = true
	srv.RequireExchangedToken = true
	serveTestWorkspace(t, srv, ln)

	cli := client.New(ln.Addr().String())
	if err := cli.Connect(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	hello, err := cli.Hello()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, feature := range hello.Capabilities.Features {
		if feature == protocol.FeatureTokenExchange {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("hello features = %v", hello.Capabilities.Features)
	}
	if _, err := cli.Auth(testAuthToken); err == nil {
		t.Fatal("bootstrap Auth succeeded while require_exchanged_token is set")
	}
	issued, err := cli.ExchangeToken(protocol.GrantBootstrap, testAuthToken)
	if err != nil || !strings.HasPrefix(issued.Token, "dm1.") || issued.Principal != "developer" {
		t.Fatalf("exchange = %+v err=%v", issued, err)
	}
	auth, err := cli.Auth(issued.Token)
	if err != nil || !auth.Authenticated {
		t.Fatalf("Auth(issued) = %+v err=%v", auth, err)
	}
}

func TestAuthenticateExchangesBootstrapToken(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := server.New(ln.Addr().String())
	srv.AuthToken = testAuthToken
	srv.RootPath = t.TempDir()
	srv.DisableWatch = true
	srv.RequireExchangedToken = true
	serveTestWorkspace(t, srv, ln)

	cli := client.New(ln.Addr().String())
	if err := cli.Connect(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	if _, err := cli.Hello(); err != nil {
		t.Fatal(err)
	}
	auth, err := cli.Authenticate(testAuthToken)
	if err != nil || !auth.Authenticated {
		t.Fatalf("Authenticate() = %+v err=%v", auth, err)
	}
}

func TestHelloWorkspaceProfileAndCreateSessionExtraIgnore(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("vendor/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := server.New(ln.Addr().String())
	srv.AuthToken = testAuthToken
	srv.RootPath = root
	srv.DisableWatch = true
	serveTestWorkspace(t, srv, ln)

	cli := client.New(ln.Addr().String())
	if err := cli.Connect(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	hello, err := cli.Hello()
	if err != nil || hello.WorkspaceProfile == nil {
		t.Fatalf("Hello() = %+v err=%v", hello, err)
	}
	foundVendor := false
	for _, name := range hello.WorkspaceProfile.IgnoreDirs {
		if name == "vendor" {
			foundVendor = true
		}
	}
	if !foundVendor {
		t.Fatalf("inferred ignores = %v", hello.WorkspaceProfile.IgnoreDirs)
	}
	if _, err := cli.Authenticate(testAuthToken); err != nil {
		t.Fatal(err)
	}
	cli.ExtraIgnoreDirs = []string{"coverage"}
	if _, err := cli.CreateSession("profile-client", 30); err != nil {
		t.Fatal(err)
	}
	if !srv.Backend.IsIgnoredDir("coverage") {
		t.Fatal("CreateSession extra ignore was not applied")
	}
}

func TestTokenExchangeClientCertificate(t *testing.T) {
	caFile, serverCert, serverKey, clientCert, clientKey := writeMTLSCertificates(t)
	serverTLS, err := server.LoadServerTLSConfig(serverCert, serverKey)
	if err != nil {
		t.Fatal(err)
	}
	pem, err := os.ReadFile(caFile)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		t.Fatal("client CA PEM was empty")
	}
	serverTLS.ClientCAs = pool
	serverTLS.ClientAuth = tls.VerifyClientCertIfGiven

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := server.New(ln.Addr().String())
	srv.AuthToken = testAuthToken
	srv.RootPath = t.TempDir()
	srv.DisableWatch = true
	tlsListener := tls.NewListener(ln, serverTLS)
	serveTestWorkspace(t, srv, tlsListener)

	clientTLS, err := client.LoadTLSConfig(caFile, "localhost", false)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := tls.LoadX509KeyPair(clientCert, clientKey)
	if err != nil {
		t.Fatal(err)
	}
	clientTLS.Certificates = []tls.Certificate{cert}

	cli := client.New(ln.Addr().String())
	cli.TLSConfig = clientTLS
	if err := cli.Connect(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	if _, err := cli.Hello(); err != nil {
		t.Fatal(err)
	}
	issued, err := cli.ExchangeToken(protocol.GrantClientCertificate, "")
	if err != nil || issued.Principal != "alice@corp" || !strings.HasPrefix(issued.Token, "dm1.") {
		t.Fatalf("client-certificate exchange = %+v err=%v", issued, err)
	}
	if auth, err := cli.Auth(issued.Token); err != nil || !auth.Authenticated {
		t.Fatalf("Auth(issued cert token) = %+v err=%v", auth, err)
	}

	plain := client.New(ln.Addr().String())
	plainTLS, err := client.LoadTLSConfig(caFile, "localhost", false)
	if err != nil {
		t.Fatal(err)
	}
	plain.TLSConfig = plainTLS
	if err := plain.Connect(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = plain.Close() })
	if _, err := plain.Hello(); err != nil {
		t.Fatal(err)
	}
	if _, err := plain.ExchangeToken(protocol.GrantClientCertificate, ""); err == nil {
		t.Fatal("client-certificate grant succeeded without a client cert")
	}
}
