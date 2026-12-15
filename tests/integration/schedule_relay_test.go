package integration

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"developer-mount/internal/client"
	"developer-mount/internal/schedule"
	"developer-mount/internal/server"
)

func TestRelaySplice(t *testing.T) {
	srvAddr, clientTLS := startTLSWorkspace(t)
	svc, schedAddr := startScheduler(t)
	dead := []string{"127.0.0.1:1"}
	registerWorkspace(t, schedAddr, "ws-relay", srvAddr, dead, dead)

	first := openClientEndpoint(t, schedAddr, "ws-relay", dead, dead, svc)
	second := openClientEndpoint(t, schedAddr, "ws-relay", dead, dead, svc)
	left, firstSession := exchangeSession(t, first.Addr, clientTLS, "relay-client-a")
	right, secondSession := exchangeSession(t, second.Addr, clientTLS, "relay-client-b")
	defer left.Close()
	defer right.Close()
	if firstSession == 0 || secondSession == 0 || firstSession == secondSession {
		t.Fatalf("sessions = %d and %d, want two distinct sessions", firstSession, secondSession)
	}
	if svc.PeerBytes() != 0 {
		t.Fatalf("PeerBytes = %d, want 0", svc.PeerBytes())
	}
	if svc.RelayBytes() == 0 {
		t.Fatal("RelayBytes = 0, want the spliced mount payload")
	}
	rejectUsedTicket(t, schedAddr, first.Ticket)
	rejectUsedTicket(t, schedAddr, second.Ticket)
}

func startTLSWorkspace(t testing.TB) (string, *tls.Config) {
	t.Helper()
	srv, clientTLS := startTLSFileServer(t)
	return srv.Addr, clientTLS
}

func startTLSFileServer(t testing.TB) (*server.Server, *tls.Config) {
	t.Helper()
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
	return srv, clientTLS
}

func startScheduler(t testing.TB) (*schedule.Service, string) {
	t.Helper()
	return startSchedulerWithLimits(t, schedule.RelayLimits{})
}

func startSchedulerWithLimits(t testing.TB, limits schedule.RelayLimits) (*schedule.Service, string) {
	t.Helper()
	svc, err := schedule.NewServiceWithRelayLimits(limits)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() { _ = svc.Serve(ln) }()
	return svc, ln.Addr().String()
}

func registerWorkspace(t testing.TB, schedAddr, id, bridge string, tcp, udp []string) *schedule.Endpoint {
	t.Helper()
	endpoint, err := schedule.ServeWorkspace(context.Background(), schedule.JoinConfig{
		SchedAddr:    schedAddr,
		WorkspaceID:  id,
		Credential:   "relay-registration-credential",
		BridgeAddr:   bridge,
		AdvertiseTCP: tcp,
		AdvertiseUDP: udp,
	})
	if err != nil {
		t.Fatalf("ServeWorkspace() error = %v", err)
	}
	t.Cleanup(func() { _ = endpoint.Close() })
	return endpoint
}

func openClientEndpoint(t testing.TB, schedAddr, id string, tcp, udp []string, meter *schedule.Service) *schedule.Endpoint {
	t.Helper()
	endpoint, err := schedule.OpenLocalEndpoint(context.Background(), schedule.JoinConfig{
		SchedAddr:    schedAddr,
		WorkspaceID:  id,
		AdvertiseTCP: tcp,
		AdvertiseUDP: udp,
		Meter:        meter,
	})
	if err != nil {
		t.Fatalf("OpenLocalEndpoint() error = %v", err)
	}
	t.Cleanup(func() { _ = endpoint.Close() })
	if _, _, err := net.SplitHostPort(endpoint.Addr); err != nil {
		t.Fatalf("local endpoint %q is not host:port: %v", endpoint.Addr, err)
	}
	return endpoint
}

func exchangeSession(t testing.TB, addr string, tlsConfig *tls.Config, instance string) (*client.Client, uint64) {
	t.Helper()
	cli := client.New(addr)
	cli.TLSConfig = tlsConfig
	if err := cli.Connect(); err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	hello, err := cli.Hello()
	if err != nil {
		t.Fatalf("Hello() error = %v", err)
	}
	if hello.ServerName != "devmount-server" {
		t.Fatalf("ServerName = %q, want devmount-server", hello.ServerName)
	}
	auth, err := cli.Auth(testAuthToken)
	if err != nil || !auth.Authenticated {
		t.Fatalf("Auth() authenticated=%v error=%v", auth.Authenticated, err)
	}
	session, err := cli.CreateSession(instance, 30)
	if err != nil || session.SessionID == 0 {
		t.Fatalf("CreateSession() session=%+v error=%v", session, err)
	}
	return cli, session.SessionID
}

func rejectUsedTicket(t *testing.T, schedAddr, ticket string) {
	t.Helper()
	conn, err := net.Dial("tcp", schedAddr)
	if err != nil {
		t.Fatalf("Dial() error = %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	payload, err := json.Marshal(map[string]string{"op": "redeem", "ticket": ticket, "role": "client"})
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	if _, err := conn.Write(append(payload, '\n')); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatalf("ReadString() error = %v", err)
	}
	var response struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(line), &response); err != nil {
		t.Fatalf("Unmarshal(%q) error = %v", line, err)
	}
	if response.OK || !strings.Contains(response.Error, "ticket used") {
		t.Fatalf("second redeem = %+v, want ticket used", response)
	}
}
